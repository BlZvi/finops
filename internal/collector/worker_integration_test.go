//go:build integration

package collector

import (
	"context"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Connections with unusable specs fail fast in connect.Build, which records a sync_runs row.
// That row tells us which connections each instance picked up.
func TestRunOnlyPicksOwnWorkersConnections(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	names := []string{"it-main", "it-eu", "it-us"}
	for i, w := range []string{"", "eu", "us"} {
		// assume_role without role_arn: Build fails immediately, no cloud call
		if err := st.UpsertConnection(ctx, store.Connection{ID: "itc" + names[i], Cloud: "aws", Name: names[i], Method: "assume_role",
			Mode: "read", Spec: []byte(`{}`), Worker: w, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, n := range names {
			_ = st.DeleteConnection(ctx, n)
		}
		_, _ = st.Pool.Exec(ctx, `DELETE FROM sync_runs WHERE connection_id LIKE 'itcit-%'`)
	}()
	ran := func() map[string]bool {
		rows, err := st.Pool.Query(ctx, `SELECT DISTINCT connection_id FROM sync_runs WHERE connection_id LIKE 'itcit-%'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		m := map[string]bool{}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			m[id] = true
		}
		return m
	}
	clear := func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM sync_runs WHERE connection_id LIKE 'itcit-%'`) }

	clear()
	if err := Run(ctx, st, Options{Worker: "eu"}); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 1 || !got["itcit-eu"] {
		t.Fatalf("worker eu ran %v", got)
	}
	clear()
	if err := Run(ctx, st, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 1 || !got["itcit-main"] {
		t.Fatalf("default instance ran %v", got)
	}
	clear()
	if err := Run(ctx, st, Options{Connection: "it-us"}); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 1 || !got["itcit-us"] {
		t.Fatalf("--connection ran %v", got)
	}
}

func TestRecordMetricTracksChange(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	orig := core.CostMetric
	defer func() { core.CostMetric = orig }()
	_, _ = st.Pool.Exec(ctx, `DELETE FROM settings WHERE key IN ('cost_metric','cost_metric_since')`)

	core.CostMetric = core.MetricAmortized
	if err := RecordMetric(ctx, st); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.GetSetting(ctx, "cost_metric"); v != "amortized" {
		t.Fatalf("metric=%q", v)
	}
	// backdate the marker, then re-record the same metric: the date must not move
	_ = st.SetSetting(ctx, "cost_metric_since", "2020-01-01")
	if err := RecordMetric(ctx, st); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.GetSetting(ctx, "cost_metric_since"); v != "2020-01-01" {
		t.Fatalf("unchanged metric moved the since date to %q", v)
	}
	// changing the metric moves it
	core.CostMetric = core.MetricActual
	if err := RecordMetric(ctx, st); err != nil {
		t.Fatal(err)
	}
	m, _ := st.GetSetting(ctx, "cost_metric")
	since, _ := st.GetSetting(ctx, "cost_metric_since")
	if m != "actual" || since == "2020-01-01" {
		t.Fatalf("metric=%q since=%q", m, since)
	}
}
