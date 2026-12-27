package dashboard

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/commitments"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
)

type Data struct {
	Snapshots     []fleet.Snapshot
	Policy        insights.Policy
	Usage         insights.Usage
	Ledger        []insights.Remediation
	Commitments   *commitments.Report
	Owner         string
	MonthlyBudget float64
	DemoLedger    bool
}

// Build an isolated view before any per-ID lookup, preview or aggregate.
// A scoped user cannot switch back to an unrestricted owner via query params.
func (d Data) personal() Data {
	owner := d.Owner
	p := Data{Policy: d.Policy, Usage: d.Usage, Owner: owner, MonthlyBudget: d.MonthlyBudget, DemoLedger: d.DemoLedger}
	for _, s := range d.Snapshots {
		// Pod metadata has no owner tag. A node can host other teams' workloads.
		x := fleet.Snapshot{Demo: s.Demo, AsOf: s.AsOf, Source: "Personal inventory"}
		for _, r := range s.Resources {
			a := fleet.Resolve(r)
			if a.Tags["owner"] == owner && !slices.Contains(a.Conflicts, "owner") {
				x.Resources = append(x.Resources, r)
			}
		}
		p.Snapshots = append(p.Snapshots, x)
	}
	for _, x := range d.Ledger {
		if x.Owner == owner {
			p.Ledger = append(p.Ledger, x)
		}
	}
	return p
}

func WithData(load Loader, history HistoryLoader, d Data) http.Handler {
	if d.Owner == "" {
		return buildHandler(load, history, d)
	}
	owner := d.Owner
	d = d.personal()
	return buildHandler(func(ctx context.Context) (allocation.Report, error) {
		rep, err := load(ctx)
		rep.Sources = []allocation.Source{}
		all := rep.Lines
		rep.Lines = []allocation.Line{}
		for _, line := range all {
			if line.Owner == owner {
				rep.Lines = append(rep.Lines, line)
			}
		}
		return rep, err
	}, func(ctx context.Context, t time.Time, p allocation.Period) (allocation.History, error) {
		h, err := history(ctx, t, p)
		h.Sources = []allocation.Source{}
		all := h.Lines
		h.Lines = []allocation.Series{}
		for _, line := range all {
			if line.Owner == owner {
				h.Lines = append(h.Lines, line)
			}
		}
		return h, err
	}, d)
}
func mountInsights(mux *http.ServeMux, d Data, history HistoryLoader) {
	mux.HandleFunc("GET /api/v1/insights", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for key, v := range q {
			if len(v) != 1 || !slices.Contains([]string{"account", "cloud", "range", "window", "through", "compare", "usageDays"}, key) {
				fail(w, 400, "unknown or repeated parameter")
				return
			}
		}
		now := time.Now().UTC()
		window := q.Get("window")
		if window == "" {
			window = "7d"
		}
		p, err := allocation.HistoryPeriod(now, window, q.Get("through"))
		if err != nil || p.Monthly {
			fail(w, 400, "choose 7d, 30d or 90d and a completed UTC date")
			return
		}
		label := q.Get("range")
		if label == "" {
			label = "1mo"
		}
		if spans, err := allocation.Horizons(now, []string{label}); err != nil || spans[0].End.After(now.AddDate(5, 0, 0)) {
			fail(w, 400, "invalid forecast range")
			return
		}
		days := 14
		if q.Get("usageDays") != "" {
			days, err = strconv.Atoi(q.Get("usageDays"))
			if err != nil || days < 7 || days > 30 {
				fail(w, 400, "choose 7 to 30 usage days")
				return
			}
		}
		accounts := map[string]bool{}
		inScope := func(cloud, id string) bool {
			if q.Get("cloud") != "" && cloud != q.Get("cloud") {
				return false
			}
			accounts[id] = true
			return q.Get("account") == "" || id == q.Get("account")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		// Savings needs two complete weeks even when the selected period is shorter.
		wide := p
		if len(d.Ledger) > 0 {
			wide.Previous = p.Until.AddDate(0, 0, -180)
		}
		showBudget := d.Owner != "" && d.MonthlyBudget > 0 && q.Get("cloud") == "" && q.Get("account") == ""
		lastDay := p.Until.AddDate(0, 0, -1)
		firstDay := lastDay.AddDate(0, 0, 1-lastDay.Day())
		if showBudget && firstDay.Before(wide.Previous) {
			wide.Previous = firstDay
		}
		h, billErr := history(ctx, now, wide)
		lines := []allocation.Series{}
		if billErr == nil {
			for _, l := range h.Lines {
				if inScope(l.Cloud, l.Account) {
					lines = append(lines, l)
				}
			}
		}
		h.Lines = lines
		ledger := []insights.Remediation{}
		for _, entry := range d.Ledger {
			if inScope(entry.Cloud, entry.Account) && d.DemoLedger == h.Demo {
				ledger = append(ledger, entry)
			}
		}
		var coverage *commitments.Report
		if d.Commitments != nil {
			report := *d.Commitments
			report.Lines = []commitments.Line{}
			for _, l := range d.Commitments.Lines {
				if inScope(l.Cloud, l.Account) {
					report.Lines = append(report.Lines, l)
				}
			}
			coverage = &report
		}
		observations := []insights.Observation{}
		selected := make([]fleet.Snapshot, 0, len(d.Snapshots))
		for _, s := range d.Snapshots {
			scoped := s
			scoped.Resources = nil
			scoped.Pods = nil
			var daily float64
			var missing int
			for _, item := range s.Resources {
				if !inScope(item.Cloud, item.Account) {
					continue
				}
				scoped.Resources = append(scoped.Resources, item)
				if item.Hourly == nil {
					missing++
				} else {
					daily += *item.Hourly * 24
				}
			}
			selected = append(selected, scoped)
			observations = append(observations, insights.Observation{At: s.AsOf, Daily: daily, Count: len(scoped.Resources), Unpriced: missing})
		}
		ids := []string{}
		for id := range accounts {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		result := map[string]any{"personalOwner": d.Owner, "accounts": ids, "observations": observations, "from": p.From.Format(time.DateOnly), "through": p.Until.AddDate(0, 0, -1).Format(time.DateOnly),
			"previous": p.Previous.Format(time.DateOnly), "window": window, "usageDays": days, "billingDemo": h.Demo, "billingError": billErr != nil,
			"drivers": insights.Drivers(h, p), "reconciliation": insights.Reconcile(selected, h, p), "savings": insights.Outcomes(ledger, h), "commitments": coverage}
		n := len(selected)
		if showBudget && billErr == nil {
			result["budget"] = insights.MonthlyBalance(h, firstDay, p.Until, d.MonthlyBudget)
		}
		if n < 2 && q.Has("compare") {
			fail(w, 400, "no earlier inventory")
			return
		}
		if n > 0 {
			current := selected[n-1]
			f, rows, err := current.Analyze(label, 0, nil)
			if err != nil {
				fail(w, 400, err.Error())
				return
			}
			result["forecast"] = f
			result["governance"] = insights.Summarize(current.AsOf, rows, d.Policy)
			result["usage"] = d.Usage.Analyze(rows, current.AsOf, days)
			result["resources"] = rows
			if n > 1 {
				i := n - 2
				if v := q.Get("compare"); v != "" {
					i, err = strconv.Atoi(v)
					if err != nil || i < 0 || i >= n-1 {
						fail(w, 400, "invalid comparison index")
						return
					}
				}
				_, before, _ := selected[i].Analyze("1d", 0, nil)
				_, after, _ := current.Analyze("1d", 0, nil)
				result["compare"] = i
				result["changes"] = insights.Changes(before, after)
			}
		}
		respond(w, result)
	})
}
