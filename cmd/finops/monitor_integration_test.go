//go:build integration

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/pilot"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func TestDatabaseDashboardRejectsMissingLogins(t *testing.T) {
	if os.Getenv(store.DatabaseURLEnv) == "" {
		t.Skip("integration database not configured")
	}
	// An invalid listen address makes a regression fail instead of blocking.
	file := filepath.Join(t.TempDir(), "missing-viewers.json")
	cmd := dashboardCmd()
	cmd.SetArgs([]string{"--worker", "test", "--viewers", file, "--addr", "bad:address:format"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "missing-viewers.json") {
		t.Fatalf("expected viewer configuration error before binding a socket, got %v", err)
	}
}

func TestPilotDashboardRefresh(t *testing.T) {
	if os.Getenv(store.DatabaseURLEnv) == "" {
		t.Skip("integration database not configured")
	}
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const worker = "it-pilot-dashboard"
	p, err := pilot.New(worker, []connect.SpecFile{{Cloud: "gcp", Name: "it-dashboard", Worker: worker, Method: "adc", Params: map[string]string{
		"billing_mode": "allocation", "project_id": "project-abc", "job_project": "example-host", "billing_export_table": "project-bills.ds.charges", "inventory": "true",
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := json.Marshal(p.Targets)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = st.Pool.Exec(ctx, "DELETE FROM inventory_snapshots WHERE worker=$1", worker) }()
	h, err := (monitorOptions{managed: p}).database("127.0.0.1:8096", st, worker, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	readMonitor(t, h, "/api/v1/resources", "", "", "", 404)
	s := readMonitor(t, readiness(p, st, 36*time.Hour, false), "/readyz", "", "", "", 503)
	if !strings.Contains(s, `"billingStatus":"pending"`) || !strings.Contains(s, `"inventoryStatus":"pending"`) {
		t.Fatal(s)
	}
	if b := readMonitor(t, readiness(p, st, 36*time.Hour, true), "/readyz", "", "", "", 503); strings.TrimSpace(b) != `{"ready":false}` {
		t.Fatal(b)
	}
	for i, name := range []string{"snapshot-a", "snapshot-b"} {
		at := time.Now().UTC().Add(time.Duration(i-2) * time.Minute)
		snap := fleet.Snapshot{Source: "integration", AsOf: at, Resources: []fleet.Resource{{ID: "test", Name: name, Cloud: "gcp", Account: "project-abc", Kind: "Disk"}}}
		b, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.Pool.Exec(ctx, "INSERT INTO inventory_snapshots(worker,observed_at,targets,snapshot) VALUES($1,$2,$3,$4)", worker, at, targets, b); err != nil {
			t.Fatal(err)
		}
		if err = p.Restore(ctx, st); err != nil {
			t.Fatal(err)
		}
		reply := readMonitor(t, h, "/api/v1/resources", "", "", "", 200)
		if !strings.Contains(reply, name) || i > 0 && strings.Contains(reply, "snapshot-a") {
			t.Fatal(reply)
		}
		readMonitor(t, h, "/api/v1/insights", "", "", "", 200)
	}
}
