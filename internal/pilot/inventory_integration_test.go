//go:build integration

package pilot

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func TestPilotRestartAndReadiness(t *testing.T) {
	if os.Getenv(store.DatabaseURLEnv) == "" {
		t.Skip("integration database not configured")
	}
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(st.Migrate(ctx))
	files := readers()
	p := mustPlan(t, files)
	cleanup := func() {
		_, _ = st.Pool.Exec(ctx, "DELETE FROM inventory_snapshots WHERE worker=$1", testWorker)
		for _, v := range p.Targets {
			_, _ = st.Pool.Exec(ctx, "DELETE FROM cost_daily WHERE account_id=$1 AND cloud=$2", v.Account, v.Cloud)
			_, _ = st.Pool.Exec(ctx, "DELETE FROM accounts WHERE account_id=$1 AND cloud=$2", v.Account, v.Cloud)
			_, _ = st.Pool.Exec(ctx, "DELETE FROM sync_runs WHERE connection_id IN (SELECT id FROM connections WHERE name=$1)", v.Name)
			_ = st.DeleteConnection(ctx, v.Name)
		}
	}
	cleanup()
	defer cleanup()
	check(st.ApplyAllocations(ctx, p.Worker, p.Connections))
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	status := func(p *Plan, tm time.Time, want bool) Status {
		t.Helper()
		s, err := p.Readiness(ctx, st, tm, 36*time.Hour)
		if err != nil || s.Ready != want || len(s.Sources) != 4 {
			t.Fatalf("readiness: %+v, %v", s, err)
		}
		return s
	}
	if s := status(p, now, false); s.Sources[0].Billing != "pending" || s.Sources[1].InventoryStatus != "disabled" {
		t.Fatal(s)
	}
	check(st.InsertSyncRun(ctx, store.SyncRun{Started: at, ConnectionID: p.Connections[0].ID, Status: "error"}))
	if status(p, now, false).Sources[0].Billing != "error" {
		t.Fatal("initial connection failure hidden")
	}
	for i, v := range p.Targets {
		id := p.Connections[i].ID
		check(st.UpsertAccount(ctx, store.Account{Cloud: v.Cloud, ID: v.Account, ConnectionID: id}, "read"))
		check(st.TouchAccount(ctx, v.Cloud, v.Account))
		check(st.InsertSyncRun(ctx, store.SyncRun{Started: now, ConnectionID: id, Status: "ok"}))
	}
	if status(p, now, false).Sources[0].Billing != "empty" {
		t.Fatal("empty account marked ready")
	}
	day := now.Truncate(24*time.Hour).AddDate(0, 0, -1)
	for _, v := range p.Targets {
		check(st.ReplaceCosts(ctx, v.Cloud, v.Account, day, []core.CostRow{core.AllocationRow(day, "USD", 0, "team", "ci", "24h")}, true))
	}
	if s := status(p, now, false); s.Sources[0].Billing != "ok" || s.Sources[0].InventoryStatus != "pending" {
		t.Fatal(s)
	}
	check(p.runInventory(ctx, st, at, testInventory))
	s := status(p, now, true)
	if s.Sources[0].Unpriced != 1 || s.Sources[2].Resources != 1 || s.Sources[3].Resources != 0 || s.InventoryAt == nil || !s.InventoryAt.Equal(at) {
		t.Fatal(s)
	}
	restarted := mustPlan(t, files)
	check(st.ApplyAllocations(ctx, restarted.Worker, restarted.Connections))
	check(restarted.Restore(ctx, st))
	status(restarted, now, true)
	failure := func(ctx context.Context, target Target, spec connect.Spec) ([]fleet.Resource, error) {
		if target.Cloud == "aws" {
			return nil, errors.New("permission denied")
		}
		return testInventory(ctx, target, spec)
	}
	if err := restarted.runInventory(ctx, st, at.Add(time.Minute), failure); err == nil {
		t.Fatal("accepted partial refresh")
	}
	if s := status(restarted, now, false); s.Sources[2].InventoryStatus != "error" || s.Sources[2].Resources != 1 || !s.InventoryAt.Equal(at) {
		t.Fatal(s)
	}
	check(restarted.runInventory(ctx, st, at.Add(2*time.Minute), testInventory))
	status(restarted, now, true)
	if hist := restarted.History(); len(hist) != 2 || !hist[0].AsOf.Equal(at) {
		t.Fatal("failed refresh overwrote inventory", len(hist))
	}
	if s := status(restarted, now.Add(38*time.Hour), false); s.Sources[0].Billing != "stale" || s.Sources[0].InventoryStatus != "stale" {
		t.Fatal(s)
	}
	files[2].Regions = []string{"eu-west-1"}
	changed := mustPlan(t, files)
	check(changed.Restore(ctx, st))
	if len(changed.History()) != 0 {
		t.Fatal("resource history leaked into changed scope")
	}
	for _, role := range []string{"finops_grafana", "finops_ai"} {
		var allowed bool
		check(st.Pool.QueryRow(ctx, "SELECT has_table_privilege($1, 'inventory_snapshots', 'SELECT')", role).Scan(&allowed))
		if allowed {
			t.Fatal("snapshot exposed to reporting role", role)
		}
	}
}
