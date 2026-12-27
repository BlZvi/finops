//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestShowbackAddsUpToTheBill(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	clean := func() {
		_, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id LIKE 'it-sb-%'`)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM accounts WHERE account_id LIKE 'it-sb-%'`)
	}
	clean()
	defer clean()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	d1, d2 := today.AddDate(0, 0, -2), today.AddDate(0, 0, -1)
	// The last tag pass of it-sb-tags ran yesterday, so yesterday's tag rows are incomplete.
	if _, err := st.Pool.Exec(ctx, `INSERT INTO accounts (cloud, account_id, slow_synced_at) VALUES ('aws','it-sb-tags',$1),('gcp','it-sb-alloc',now())`, d2.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	tag := func(day time.Time, v string, c float64) core.CostRow {
		return core.CostRow{Day: day, Service: "EC2", UsageType: "tag:Owner", Tags: map[string]string{"Owner": v}, Cost: c}
	}
	if err := st.ReplaceCosts(ctx, "aws", "it-sb-tags", d1, []core.CostRow{
		{Day: d1, Service: "EC2", Cost: 100}, tag(d1, "ann", 60), tag(d1, "", 5), {Day: d2, Service: "EC2", Cost: 1000}}, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceCosts(ctx, "gcp", "it-sb-alloc", d1, []core.CostRow{
		core.AllocationRow(d1, "USD", 7, "ann", "p", ""), core.AllocationRow(d1, "USD", 3, "", "p", "")}, true); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	rows, err := st.Pool.Query(ctx, `SELECT account_id || '/' || value, sum(cost)::float8 FROM showback('Owner', $1::date, $2::date) WHERE account_id LIKE 'it-sb-%' GROUP BY 1`, d1, today)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var v float64
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		if v != 0 {
			got[k] = v
		}
	}
	want := map[string]float64{"it-sb-tags/ann": 60, "it-sb-tags/": 40, "it-sb-alloc/ann": 7, "it-sb-alloc/": 3}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %v, want %v", k, got[k], v)
		}
	}
}

func TestOldSyncRunsAreDropped(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	clean := func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM sync_runs WHERE connection_id LIKE 'it-old-%'`) }
	clean()
	defer clean()
	if _, err := st.Pool.Exec(ctx, `INSERT INTO sync_runs (connection_id, started_at, status) VALUES
		('it-old-a', now() - interval '100 days', 'ok'), ('it-old-a', now() - interval '95 days', 'error'),
		('it-old-b', now() - interval '100 days', 'ok'), ('it-old-b', now() - interval '95 days', 'partial')`); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertSyncRun(ctx, SyncRun{ConnectionID: "it-old-a", Started: time.Now(), Status: "error"}); err != nil {
		t.Fatal(err)
	}
	var a, b string
	if err := st.Pool.QueryRow(ctx, `SELECT coalesce(string_agg(status, ',' ORDER BY started_at) FILTER (WHERE connection_id='it-old-a'),''),
		coalesce(string_agg(status, ',' ORDER BY started_at) FILTER (WHERE connection_id='it-old-b'),'') FROM sync_runs`).Scan(&a, &b); err != nil {
		t.Fatal(err)
	}
	if a != "ok,error" || b != "partial" { // the last good run always stays
		t.Fatalf("a=%s b=%s", a, b)
	}
}

func TestReportQueries(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	const id = "it-rep"
	clean := func() {
		for _, table := range []string{"cost_daily", "anomalies", "budgets_snapshot"} {
			_, _ = st.Pool.Exec(ctx, `DELETE FROM `+table+` WHERE account_id=$1`, id)
		}
	}
	clean()
	defer clean()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	// A currency of its own keeps rows of other tests out of the totals.
	row := func(ago int, cost float64) core.CostRow {
		r := core.AllocationRow(today.AddDate(0, 0, -ago), "XTS", cost, "ann", "p", "")
		return r
	}
	if err := st.ReplaceCosts(ctx, "gcp", id, today.AddDate(0, 0, -20), []core.CostRow{row(0, 9999), row(1, 50000), row(7, 1), row(8, 100), row(14, 100), row(15, 7)}, true); err != nil {
		t.Fatal(err)
	}
	spends, err := st.Spends(ctx, today)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, s := range spends {
		ok = ok || s.Currency == "XTS" && s.Yesterday == 50000 && s.Week == 50001 && s.PreviousWeek == 200
	}
	if !ok {
		t.Errorf("spends: %+v", spends)
	}
	ms, err := st.Movers(ctx, today, 1)
	if err != nil || len(ms) != 1 || ms[0].Name != "p (ann)" || ms[0].Week-ms[0].PreviousWeek != 49801 {
		t.Errorf("movers: %+v %v", ms, err)
	}
	if _, err := st.SaveAnomalies(ctx, "gcp", id, []core.Anomaly{{ID: "it-rep-1", Service: "ongoing", Impact: 1e6}}); err != nil {
		t.Fatal(err)
	}
	as, err := st.RecentAnomalies(ctx, today.AddDate(0, 0, -7))
	if err != nil || len(as) == 0 || as[0].Service != "ongoing" || !as[0].StartDay.IsZero() {
		t.Errorf("anomalies: %+v %v", as, err)
	}
	if err := st.SaveBudgets(ctx, "gcp", id, []core.Budget{{Name: "over", Limit: 10, Actual: 11, Currency: "USD"}, {Name: "fine", Limit: 10, Actual: 1, Currency: "USD"}}); err != nil {
		t.Fatal(err)
	}
	bs, err := st.BudgetsAtRisk(ctx)
	found := 0
	for _, b := range bs {
		if b.AccountID == id {
			found++
			if b.Name != "over" || b.Status != "exceeded" {
				t.Errorf("budget: %+v", b)
			}
		}
	}
	if err != nil || found != 1 {
		t.Errorf("budgets: %+v %v", bs, err)
	}
}
