//go:build integration

package collector

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func openTest(t *testing.T) *store.Store {
	st, err := store.Open(context.Background())
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestBudgetAlertsOncePerThresholdAndMonth(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	clean := func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM settings WHERE key LIKE 'budget:aws/it-bud/%'`) }
	clean()
	defer clean()
	got := captureEvents(t)
	opts := Options{Notifier: notify.New([]notify.Channel{{Name: "t", Kind: notify.KindWebhook, URL: got.url}})}
	opts.defaults()
	march := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	for i, step := range []struct {
		actual, limit float64
		day           time.Time
		want          int
	}{
		{50, 100, march, 0},
		{85, 100, march, 1},                   // crosses 80
		{90, 100, march, 1},                   // still 80: silent
		{101, 100, march, 2},                  // crosses 100
		{79, 100, march, 2},                   // dips
		{102, 100, march, 2},                  // and returns: silent
		{170, 200, march, 3},                  // new limit is a new budget
		{170, 200, march.AddDate(0, 1, 0), 4}, // next month
	} {
		if err := checkBudgets(ctx, st, "aws", "it-bud", []core.Budget{{Name: "b", Limit: step.limit, Actual: step.actual}}, step.day, opts); err != nil {
			t.Fatal(err)
		}
		if n := got.count(notify.BudgetThreshold); n != step.want {
			t.Fatalf("step %d: %d alerts, want %d", i, n, step.want)
		}
	}
}

// spendStub is a provider whose budgets need the month-to-date spend, like GCP's.
type spendStub struct {
	core.CloudProvider
	from    time.Time
	spend   float64
	queried bool
}

func (p *spendStub) CollectDaily(_ context.Context, _ string, from, _ time.Time) ([]core.CostRow, error) {
	p.from = from
	return []core.CostRow{{Day: from, Service: "s", Cost: 1, Currency: "EUR"}}, nil
}
func (p *spendStub) GetBudgets(context.Context, string) ([]core.Budget, error) {
	p.queried = true
	return nil, nil
}
func (p *spendStub) BudgetsForSpend(_ context.Context, _ string, spend float64, currency string) ([]core.Budget, error) {
	p.spend = spend
	return nil, nil
}

func (p *spendStub) RunAudit(context.Context, string, core.AuditOptions) (*core.AuditReport, error) {
	return &core.AuditReport{UnusedVolumes: []core.UnusedResource{{ID: "vol", Region: "r", MonthlyCost: 8}}}, nil
}

func TestStoredCostsReplaceTheBudgetQuery(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const id = "it-spend"
	clean := func() {
		_, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id=$1`, id)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM accounts WHERE account_id=$1`, id)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM savings_findings WHERE account_id=$1`, id)
	}
	clean()
	defer clean()
	if _, err := st.Pool.Exec(ctx, `INSERT INTO accounts (cloud,account_id) VALUES ('gcp',$1)`, id); err != nil {
		t.Fatal(err)
	}
	today := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	sync := func() *spendStub {
		p := &spendStub{}
		opts := Options{}
		opts.defaults()
		if _, _, err := syncAccount(ctx, st, connect.Spec{}, core.Account{Cloud: core.CloudGCP, ID: id}, p, today.AddDate(0, 0, -3), today, opts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := sync(); !p.queried {
		t.Fatal("month is not fully stored yet, the provider must be asked")
	}
	var found int
	if err := st.Pool.QueryRow(ctx, `SELECT count(*) FROM savings_findings WHERE account_id=$1 AND status='open'`, id).Scan(&found); err != nil || found != 1 {
		t.Fatalf("daily sync stored %d savings findings, want 1 (%v)", found, err)
	}
	month := []core.CostRow{{Day: today.AddDate(0, 0, -30), Service: "s", Cost: 500, Currency: "EUR"}, {Day: today.AddDate(0, 0, -10), Service: "s", Cost: 40, Currency: "EUR"},
		{Day: today.AddDate(0, 0, -10), Service: "s", UsageType: "tag:Team", Tags: map[string]string{"Team": "a"}, Cost: 40, Currency: "EUR"}}
	if err := st.ReplaceCosts(ctx, "gcp", id, today.AddDate(0, 0, -30), month, true); err != nil {
		t.Fatal(err)
	}
	if p := sync(); p.queried || p.spend != 41 {
		t.Fatalf("spend %v (queried %v), want 41 from the store", p.spend, p.queried)
	}
	// After an outage the window must reach back to the last good sync, or the month has a hole.
	if _, err := st.Pool.Exec(ctx, `UPDATE accounts SET last_synced_at=$2 WHERE account_id=$1`, id, today.AddDate(0, 0, -8)); err != nil {
		t.Fatal(err)
	}
	if p := sync(); !p.from.Equal(today.AddDate(0, 0, -11)) {
		t.Fatalf("window starts %v, want 3 days before the last sync", p.from)
	}
}
