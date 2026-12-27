// Package collector syncs cost, budget and anomaly data into the store.
package collector

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Options controls a sync.
type Options struct {
	Connection string // restrict to one connection name (runs it regardless of Worker)
	Worker     string // only connections pinned to this worker; "" = the default instance
	// SlowInterval bounds how often the billed slow passes (tag breakdowns, provider anomaly lookups)
	// run per account. Default 23h, so a daily
	// slot is not missed by the minutes the previous pass took. ForceSlow runs them on every sync (manual `finops sync`).
	SlowInterval       time.Duration
	ForceSlow          bool
	InitialBillingDays int       // one-time allocation history for a new managed account
	Days               int       // window length; default Backfill
	Backfill           int       // default 3
	Thresholds         []float64 // budget percent thresholds, default 80,100
	MinImpact          float64   // smallest daily increase that app-side detection reports (default 100)
	Notifier           *notify.Notifier
}

func (o *Options) defaults() {
	if o.Backfill <= 0 {
		o.Backfill = 3
	}
	if o.Days <= 0 {
		o.Days = o.Backfill
	}
	if len(o.Thresholds) == 0 {
		o.Thresholds = []float64{80, 100}
	}
	if o.MinImpact <= 0 {
		o.MinImpact = 100
	}
	if o.SlowInterval <= 0 {
		o.SlowInterval = 23 * time.Hour
	}
}

// RecordMetric stores the active cost metric and the date it took effect. When it differs from
// the stored one the history before today uses the old definition; this is logged loudly and the
// "since" date shown on the dashboards moves to today. Rewrite history with `finops sync --days N`.
func RecordMetric(ctx context.Context, st *store.Store) error {
	cur := core.CostMetric
	prev, err := st.GetSetting(ctx, "cost_metric")
	if err != nil {
		return err
	}
	if prev == cur {
		return nil
	}
	since := time.Now().UTC().Format("2006-01-02")
	if prev != "" {
		log.Printf("collector: cost_metric changed %s -> %s. Rows before %s still use %s; run `finops sync --days 90` (or more) to rewrite history", prev, cur, since, prev)
	}
	if err := st.SetSetting(ctx, "cost_metric", cur); err != nil {
		return err
	}
	return st.SetSetting(ctx, "cost_metric_since", since)
}

// Run syncs every enabled read connection. Per-connection failures are recorded, not returned.
func Run(ctx context.Context, st *store.Store, opts Options) error {
	opts.defaults()
	if err := RecordMetric(ctx, st); err != nil {
		log.Printf("collector: record cost metric: %v", err)
	}
	conns, err := st.ListConnections(ctx, "read", true)
	if err != nil {
		return err
	}
	resolve := connect.StoreResolver(st)
	for _, c := range conns {
		if opts.Connection != "" {
			if c.Name != opts.Connection {
				continue
			}
		} else if c.Worker != opts.Worker {
			continue
		}
		// One sync per connection at a time across all instances.
		unlock, ok, err := st.TryLock(ctx, "sync:"+c.ID)
		if err != nil {
			log.Printf("collector: lock %s: %v", c.Name, err)
			continue
		}
		if !ok {
			log.Printf("collector: %s is being synced by another instance, skipping", c.Name)
			continue
		}
		syncConnection(ctx, st, c, resolve, opts)
		unlock()
	}
	return nil
}

// SyncWriteAccounts registers accounts of write connections (sets write_connection_id).
func SyncWriteAccounts(ctx context.Context, st *store.Store) error {
	unlock, ok, err := st.TryLock(ctx, "write-accounts")
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer unlock()
	conns, err := st.ListConnections(ctx, "write", true)
	if err != nil {
		return err
	}
	resolve := connect.StoreResolver(st)
	var errs []error
	for _, c := range conns {
		spec, err := connect.FromStore(c)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		res, err := connect.Build(ctx, spec, resolve)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			continue
		}
		for _, a := range res.Accounts {
			if err := st.UpsertAccount(ctx, store.Account{Cloud: string(a.Cloud), ID: a.ID, Name: a.Name, ConnectionID: c.ID}, "write"); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func syncConnection(ctx context.Context, st *store.Store, c store.Connection, resolve connect.Resolver, opts Options) {
	started := time.Now()
	run := store.SyncRun{ConnectionID: c.ID, Started: started, Status: "ok"}
	var notes []string
	fail := func(err error) {
		run.Status, run.Error = "error", err.Error()
		finish(ctx, st, c, run, opts)
	}

	billedStart := core.BilledAPIRequests.Load()
	spec, err := connect.FromStore(c)
	if err != nil {
		fail(err)
		return
	}
	res, err := connect.Build(ctx, spec, resolve)
	if err != nil {
		fail(err)
		return
	}
	notes = append(notes, res.Warnings...)
	for _, a := range res.Accounts {
		if err := st.UpsertAccount(ctx, store.Account{Cloud: string(a.Cloud), ID: a.ID, Name: a.Name, ConnectionID: c.ID}, "read"); err != nil {
			fail(err)
			return
		}
	}

	today := time.Now().UTC().Truncate(24 * time.Hour)
	from := today.AddDate(0, 0, -opts.Days)
	if spec.Params["billing_mode"] == core.AllocationUsage && opts.Days < 7 && !opts.ForceSlow {
		from = today.AddDate(0, 0, -7)
	}

	var mu sync.Mutex
	failed := 0
	var g errgroup.Group
	g.SetLimit(4)
	for _, a := range res.Accounts {
		a := a
		prov := res.Providers[a.ID]
		g.Go(func() error {
			n, accNotes, err := syncAccount(ctx, st, spec, a, prov, from, today, opts)
			mu.Lock()
			defer mu.Unlock()
			run.Rows += n
			notes = append(notes, accNotes...)
			if err != nil {
				failed++
				notes = append(notes, fmt.Sprintf("%s: %v", a.ID, err))
			}
			return nil
		})
	}
	_ = g.Wait()

	switch {
	case failed > 0 && failed == len(res.Accounts):
		run.Status = "error"
	case failed > 0 || len(res.Warnings) > 0:
		run.Status = "partial"
	}
	run.Error = strings.Join(notes, "; ")
	run.Billed = int(core.BilledAPIRequests.Load() - billedStart)
	finish(ctx, st, c, run, opts)
}

func finish(ctx context.Context, st *store.Store, c store.Connection, run store.SyncRun, opts Options) {
	if err := st.InsertSyncRun(ctx, run); err != nil {
		log.Printf("collector: record sync run: %v", err)
	}
	if run.Status == "error" {
		log.Printf("collector: sync failed for %s (see sync_runs for details)", c.Name)
		opts.Notifier.Send(ctx, notify.Event{Type: notify.SyncFailed, Severity: "error",
			Cloud: c.Cloud, Title: "Sync failed: " + c.Name, Text: run.Error,
			Data: map[string]any{"connection": c.Name}})
	}
}

// CollectAllocations is used by both sync and connections test so a test
// exercises the same tag permissions, scope and currency checks as a sync.
func CollectAllocations(ctx context.Context, prov core.CloudProvider, params map[string]string, id string, from, to time.Time) ([]core.CostRow, error) {
	cc, ok := prov.(core.AllocationCollector)
	if !ok {
		return nil, fmt.Errorf("provider does not collect allocations")
	}
	keys, err := core.Keys(params)
	if err != nil {
		return nil, err
	}
	rows, err := cc.CollectAllocations(ctx, id, from, to, keys)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.UsageType != core.AllocationUsage || r.Day.Before(from) || r.Day.After(to) || strings.TrimSpace(r.Currency) == "" || math.IsNaN(r.Cost) || math.IsInf(r.Cost, 0) {
			return nil, fmt.Errorf("invalid allocation row for %s", id)
		}
	}
	return rows, nil
}

func syncAccount(ctx context.Context, st *store.Store, spec connect.Spec, a core.Account, prov core.CloudProvider,
	from, today time.Time, opts Options) (int, []string, error) {
	var notes []string
	cloud := string(a.Cloud)
	// An account reachable through two connections must not be written concurrently.
	unlock, got, err := st.TryLock(ctx, "acct:"+cloud+"/"+a.ID)
	if err != nil {
		return 0, nil, err
	}
	if !got {
		return 0, []string{fmt.Sprintf("%s: already being synced via another connection, skipped", a.ID)}, nil
	}
	defer unlock()
	// Allocation connections refresh a full snapshot of completed UTC days.
	// No independent tag, anomaly or monthly budget calls in this mode; anomalies come from the stored rows.
	if spec.Params["billing_mode"] == core.AllocationUsage {
		last, err := st.SlowSyncedAt(ctx, cloud, a.ID)
		if err != nil {
			return 0, nil, err
		}
		if !opts.ForceSlow && time.Since(last) < opts.SlowInterval {
			return 0, nil, nil
		}
		if last.IsZero() && !opts.ForceSlow && opts.InitialBillingDays > 0 {
			if initial := today.AddDate(0, 0, -opts.InitialBillingDays); initial.Before(from) {
				from = initial
			}
		}
		rows, err := CollectAllocations(ctx, prov, spec.Params, a.ID, from, today.AddDate(0, 0, -1))
		if err != nil {
			return 0, nil, err
		}
		if err := st.ReplaceCosts(ctx, cloud, a.ID, from, rows, true); err != nil {
			return 0, nil, err
		}
		if err := st.TouchAccount(ctx, cloud, a.ID); err != nil {
			return 0, nil, err
		}
		found, err := detect(ctx, st, cloud, a.ID, today, opts.MinImpact)
		if err == nil {
			err = saveAnomalies(ctx, st, cloud, a.ID, found, opts)
		}
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s anomalies: %v", a.ID, err))
		}
		return len(rows), notes, st.TouchSlow(ctx, cloud, a.ID)
	}
	cc, ok := prov.(core.CostCollector)
	if !ok {
		return 0, nil, fmt.Errorf("provider does not collect costs")
	}
	// Billed slow passes (tag breakdowns, provider anomaly lookups) run at most once per
	// SlowInterval per account. Tag rows therefore lag the totals by up to that long.
	last, _ := st.SlowSyncedAt(ctx, cloud, a.ID)
	slow := opts.ForceSlow || last.IsZero() || time.Since(last) >= opts.SlowInterval
	// After an outage longer than the window, reach back to the last good sync.
	synced, err := st.SyncedAt(ctx, cloud, a.ID)
	if err != nil {
		return 0, nil, err
	}
	if back := synced.UTC().Truncate(24*time.Hour).AddDate(0, 0, -opts.Backfill); !synced.IsZero() && back.Before(from) {
		from = back
	}
	var rows []core.CostRow
	var err2 error
	if tg, ok := prov.(core.TagGatedCollector); ok {
		rows, err2 = tg.CollectDailyTags(ctx, a.ID, from, today, slow)
	} else {
		rows, err2 = cc.CollectDaily(ctx, a.ID, from, today)
	}
	if err2 != nil {
		return 0, nil, err2 // GCP without export yields "gcp billing_export_table not configured"
	}
	_, gated := prov.(core.TagGatedCollector)
	if err := st.ReplaceCosts(ctx, cloud, a.ID, from, rows, slow || !gated); err != nil {
		return 0, nil, err
	}
	_ = st.TouchAccount(ctx, cloud, a.ID)

	// Budgets
	budgets, err := accountBudgets(ctx, st, cloud, a.ID, prov, today)
	if err != nil {
		notes = append(notes, fmt.Sprintf("%s budgets: %v", a.ID, err))
	}
	if len(budgets) > 0 {
		if err := st.SaveBudgets(ctx, cloud, a.ID, budgets); err != nil {
			notes = append(notes, fmt.Sprintf("%s budgets store: %v", a.ID, err))
		}
		if err := checkBudgets(ctx, st, cloud, a.ID, budgets, today, opts); err != nil {
			notes = append(notes, fmt.Sprintf("%s budget alerts: %v", a.ID, err))
		}
	}

	// Anomalies: provider-native where available, otherwise detected from the stored costs.
	var anomalies []core.Anomaly
	err = nil
	if al, ok := prov.(core.AnomalyLister); !ok {
		anomalies, err = detect(ctx, st, cloud, a.ID, today, opts.MinImpact)
	} else if slow {
		anomalies, err = al.GetAnomalies(ctx, a.ID, today.AddDate(0, 0, -30), today)
	}
	if err != nil {
		notes = append(notes, fmt.Sprintf("%s anomalies: %v", a.ID, err))
	}
	if slow {
		if err := syncSavings(ctx, st, spec, a, prov); err != nil {
			notes = append(notes, fmt.Sprintf("%s savings audit: %v", a.ID, err))
		}
		_ = st.TouchSlow(ctx, cloud, a.ID)
	}
	if err := saveAnomalies(ctx, st, cloud, a.ID, anomalies, opts); err != nil {
		notes = append(notes, fmt.Sprintf("%s anomalies store: %v", a.ID, err))
	}
	return len(rows), notes, nil
}

// detect looks for spikes in the stored costs of the last two complete days. The day before
// yesterday is checked again because providers report part of a day's cost late.
func detect(ctx context.Context, st *store.Store, cloud, id string, today time.Time, minImpact float64) ([]core.Anomaly, error) {
	series, err := st.DailyServiceCosts(ctx, cloud, id, today.AddDate(0, 0, -16))
	if err != nil {
		return nil, err
	}
	return append(DetectAnomalies(cloud, id, series, today, minImpact),
		DetectAnomalies(cloud, id, series, today.AddDate(0, 0, -1), minImpact)...), nil
}

// saveAnomalies stores anomalies and announces the ones not seen before.
func saveAnomalies(ctx context.Context, st *store.Store, cloud, id string, as []core.Anomaly, opts Options) error {
	fresh, err := st.SaveAnomalies(ctx, cloud, id, as)
	if err != nil {
		return err
	}
	for _, an := range fresh {
		opts.Notifier.Send(ctx, notify.Event{Type: notify.AnomalyDetected, Severity: "warning", Cloud: cloud, AccountID: id,
			Title: fmt.Sprintf("Cost anomaly: %s", an.Service),
			Text:  fmt.Sprintf("Impact %.2f (%s)", an.Impact, an.Source),
			Data:  map[string]any{"id": an.ID, "impact": an.Impact}})
	}
	return nil
}

// accountBudgets asks the provider for budgets. A provider that would have to query the spend
// gets it from the store, unless collection started after the month did.
func accountBudgets(ctx context.Context, st *store.Store, cloud, id string, prov core.CloudProvider, today time.Time) ([]core.Budget, error) {
	if sb, ok := prov.(core.SpendBudgeter); ok {
		spend, currency, complete, err := st.SpendSince(ctx, cloud, id, today.AddDate(0, 0, 1-today.Day()))
		if err != nil {
			return nil, err
		}
		if complete {
			return sb.BudgetsForSpend(ctx, id, spend, currency)
		}
	}
	return prov.GetBudgets(ctx, id)
}

// checkBudgets alerts once per threshold, budget limit and calendar month. The highest threshold
// already announced lives in the settings table, so later syncs and restarts stay silent.
func checkBudgets(ctx context.Context, st *store.Store, cloud, acct string, bs []core.Budget, today time.Time, opts Options) error {
	if opts.Notifier == nil || len(opts.Notifier.Channels) == 0 {
		return nil // nothing was announced, so record nothing
	}
	for _, b := range bs {
		if b.Limit <= 0 {
			continue
		}
		pct := b.Actual / b.Limit * 100
		if b.Forecast != nil {
			if f := *b.Forecast / b.Limit * 100; f > pct {
				pct = f
			}
		}
		var hit float64
		for _, t := range opts.Thresholds {
			if pct >= t && t > hit {
				hit = t
			}
		}
		if hit == 0 {
			continue
		}
		key := fmt.Sprintf("budget:%s/%s/%s", cloud, acct, b.Name)
		scope := fmt.Sprintf("%s %.2f ", today.Format("2006-01"), b.Limit)
		prev, err := st.GetSetting(ctx, key)
		if err != nil {
			return err
		}
		if s, ok := strings.CutPrefix(prev, scope); ok {
			if done, err := strconv.ParseFloat(s, 64); err == nil && done >= hit {
				continue
			}
		}
		sev := "warning"
		if hit >= 100 {
			sev = "error"
		}
		opts.Notifier.Send(ctx, notify.Event{Type: notify.BudgetThreshold, Severity: sev, Cloud: cloud, AccountID: acct,
			Title: fmt.Sprintf("Budget %s at %.0f%%", b.Name, pct),
			Text:  fmt.Sprintf("Actual %.2f of %.2f %s (threshold %.0f%%)", b.Actual, b.Limit, b.Currency, hit),
			Data:  map[string]any{"budget": b.Name, "percent": pct, "threshold": hit}})
		if err := st.SetSetting(ctx, key, scope+strconv.FormatFloat(hit, 'g', -1, 64)); err != nil {
			return err
		}
	}
	return nil
}

// DetectAnomalies flags services (or workloads) whose latest daily cost exceeds mean+3σ of the preceding
// 14 days and at least minImpact above the mean. series: service -> yyyy-mm-dd -> cost.
func DetectAnomalies(cloud, account string, series map[string]map[string]float64, today time.Time, minImpact float64) []core.Anomaly {
	var out []core.Anomaly
	// Evaluate the most recent complete day (yesterday); today is partial.
	day := today.AddDate(0, 0, -1)
	for svc, byDay := range series {
		cur, ok := byDay[day.Format("2006-01-02")]
		if !ok {
			continue
		}
		var vals []float64
		for i := 2; i <= 15; i++ {
			vals = append(vals, byDay[day.AddDate(0, 0, -(i-1)).Format("2006-01-02")])
		}
		var sum float64
		for _, v := range vals {
			sum += v
		}
		mean := sum / float64(len(vals))
		var ss float64
		for _, v := range vals {
			ss += (v - mean) * (v - mean)
		}
		sd := math.Sqrt(ss / float64(len(vals)))
		impact := cur - mean
		if cur > mean+3*sd && impact >= minImpact {
			out = append(out, core.Anomaly{
				ID:      fmt.Sprintf("finops-%s-%s-%s-%s", cloud, account, svc, day.Format("2006-01-02")),
				Service: svc, StartDay: day, EndDay: day, Impact: impact, Source: "finops"})
		}
	}
	return out
}

// ErrNoBillingTable re-exports the GCP sentinel for callers.
var ErrNoBillingTable = gcp.ErrNoBillingTable
