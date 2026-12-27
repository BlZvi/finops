package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

const testWorker = "it-pilot"

func readers() []connect.SpecFile {
	const role = "arn:aws:iam::123456780987:role/TestBilling"
	return []connect.SpecFile{
		{Name: "it-pilot-a", Cloud: "gcp", Worker: testWorker, Method: "adc", Params: map[string]string{
			"billing_mode": "allocation", "job_project": "finops-host", "project_id": "it-pilot-prod",
			"billing_export_table": "billing-data.ds.charges", "inventory": "true", "inventory_ips": "true"}},
		{Name: "it-pilot-b", Cloud: "gcp", Worker: testWorker, Method: "adc", Params: map[string]string{
			"billing_mode": "allocation", "job_project": "finops-host", "project_id": "it-pilot-dev",
			"billing_export_table": "billing-data.ds.charges"}},
		{Name: "it-pilot-c", Cloud: "aws", Worker: testWorker, Method: "gcp_federation",
			Regions: []string{"us-west-2", "us-east-1"}, Params: map[string]string{
				"billing_mode": "allocation", "role_arn": role, "audience": role, "inventory": "true", "allocation_services": "true"}},
		{Name: "it-pilot-d", Cloud: "azure", Worker: testWorker, Method: "federated_gcp", Params: map[string]string{
			"billing_mode": "allocation", "subscription_id": "00000000-0000-0000-0000-000000000009",
			"tenant_id": "test-tenant", "client_id": "test-client", "inventory": "true"}},
	}
}

func mustPlan(t *testing.T, files []connect.SpecFile) *Plan {
	t.Helper()
	p, err := New(testWorker, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPilotScope(t *testing.T) {
	files := readers()
	p := mustPlan(t, files)
	if !p.HasInventory() || len(p.Targets) != 4 || !p.Targets[0].IPs || p.Targets[1].Inventory || !p.Targets[2].Services || !slices.Equal(p.Targets[2].Regions, []string{"us-east-1", "us-west-2"}) {
		t.Fatal(p.Targets)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"billing-data", "test-tenant", "test-client", "arn:", "job_project"} {
		if strings.Contains(string(b), private) {
			t.Errorf("exposed %s", private)
		}
	}
	slices.Reverse(files[2].Regions)
	slices.Reverse(files)
	if string(mustPlan(t, files).scope) != string(p.scope) {
		t.Fatal("input order changed history")
	}
	if mustPlan(t, files[2:3]).HasInventory() {
		t.Fatal("billing-only reader enabled inventory")
	}
}

func TestPilotInvalid(t *testing.T) {
	for name, mutate := range map[string]func([]connect.SpecFile){
		"duplicate":             func(f []connect.SpecFile) { f[1].Params["project_id"] = f[0].Params["project_id"] },
		"wrong worker":          func(f []connect.SpecFile) { f[0].Worker = "other" },
		"secret":                func(f []connect.SpecFile) { f[1].Secret = map[string]string{"access_key": "env:NEVER_RESOLVE"} },
		"table":                 func(f []connect.SpecFile) { f[1].Params["billing_export_table"] = "invalid" },
		"scan limit":            func(f []connect.SpecFile) { f[1].Params["max_scan_gb"] = "0" },
		"flag":                  func(f []connect.SpecFile) { f[1].Params["inventory"] = "ture" },
		"IPs without inventory": func(f []connect.SpecFile) { f[1].Params["inventory_ips"] = "true" },
		"role":                  func(f []connect.SpecFile) { f[2].Params["role_arn"] = "other" },
		"AWS IPs":               func(f []connect.SpecFile) { f[2].Params["inventory_ips"] = "true" },
		"all regions":           func(f []connect.SpecFile) { f[2].Regions = nil },
		"invalid region":        func(f []connect.SpecFile) { f[2].Regions = []string{"*"} },
		"duplicate regions":     func(f []connect.SpecFile) { f[2].Regions = []string{"us-east-1", "us-east-1"} },
		"discovery":             func(f []connect.SpecFile) { f[3].Discover = true },
		"write":                 func(f []connect.SpecFile) { f[3].Mode = "write" },
	} {
		t.Run(name, func(t *testing.T) {
			f := readers()
			mutate(f)
			if _, err := New(testWorker, f, nil); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}

func testInventory(_ context.Context, t Target, s connect.Spec) ([]fleet.Resource, error) {
	if s.Name != t.Name || s.Mode != "read" || !t.Inventory {
		return nil, errors.New("wrong reader")
	}
	if t.Cloud == "azure" {
		return nil, nil
	}
	return []fleet.Resource{{ID: t.Account + "-disk", Cloud: t.Cloud, Account: t.Account, Kind: "Disk", Location: "us-east-1", Class: "test", Tags: map[string]string{"owner": "test", "private": "skip"}}}, nil
}

func TestPilotCollect(t *testing.T) {
	rates := []fleet.SKU{{Cloud: "aws", Location: "us-east-1", Kind: "Disk", Class: "test", Hourly: fleet.USD(0.05), Source: "approved"}}
	files := readers()
	p, err := New(testWorker, files, rates)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	snap, failed, err := p.collect(ctx, now, testInventory)
	if err != nil || len(failed) != 0 || len(snap.Resources) != 2 {
		t.Fatal(snap, failed, err)
	}
	if r := snap.Resources[1]; r.Hourly == nil || *r.Hourly != 0.05 || r.Tags["private"] != "" || r.Tags["owner"] != "test" {
		t.Fatal(r)
	}
	for _, change := range []func(*fleet.Resource){
		func(r *fleet.Resource) { r.Account = "other" },
		func(r *fleet.Resource) { r.Location = "us-east-2" },
		func(r *fleet.Resource) { r.Cloud = "azure" },
	} {
		got, failed, err := p.collect(ctx, now, func(ctx context.Context, t Target, s connect.Spec) ([]fleet.Resource, error) {
			rows, err := testInventory(ctx, t, s)
			if t.Cloud == "aws" {
				change(&rows[0])
			}
			return rows, err
		})
		if err == nil || len(got.Resources) > 0 || len(failed) != 1 || !failed["it-pilot-c"] {
			t.Fatal("published partial or wrong-account inventory", err, failed)
		}
	}
	files[2].Params["inventory_catalog"] = "true"
	if _, err := New(testWorker, files, rates); err == nil {
		t.Fatal("accepted overlapping price sources")
	}
}
