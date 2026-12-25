package gcp

import (
	"math"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestInventoryRateVM(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hourly float64
	}{
		{"e2-standard-4", .13402284}, {"e2-medium", .03350571}, {"e2-custom-24-49152", .696998016},
		{"n2-custom-24-49152", 1.010142}, {"n2-standard-2", .097118}, {"n2-standard-16", .776944},
		{"n2-custom-2-32768-ext", 0}, {"unknown", 0},
	} {
		got, priced := iowaVM(tc.name)
		if math.Abs(got-tc.hourly) > 1e-10 || priced != (tc.hourly != 0) {
			t.Errorf("%s got %f, priced=%v", tc.name, got, priced)
		}
	}
	p := inventoryLabels{}
	vm := &computepb.Instance{Status: new("RUNNING"), Zone: new("zones/us-central1-c"), MachineType: new("machineTypes/e2-standard-4")}
	if r := p.vm(vm); r.Unpriced || r.State != "running" || r.Hourly == 0 {
		t.Fatal(r)
	}
	vm.Zone = new("zones/europe-west1-b")
	if r := p.vm(vm); !r.Unpriced {
		t.Fatal("out-of-region VM priced at Iowa rates")
	}
	vm.Zone = new("zones/us-central1-a")
	vm.Scheduling = &computepb.Scheduling{ProvisioningModel: new("SPOT")}
	if r := p.vm(vm); !r.Unpriced {
		t.Fatal("spot charged as standard")
	}
	vm.Status = new("TERMINATED")
	if r := p.vm(vm); r.Unpriced || r.Hourly != 0 || r.State != "stopped" {
		t.Fatal(r)
	}
}

func TestProvisionedDiskRate(t *testing.T) {
	p := inventoryLabels{}
	d := &computepb.Disk{Type: new("diskTypes/hyperdisk-balanced"), Zone: new("zones/us-central1-f"), SizeGb: new(int64(100)), ProvisionedIops: new(int64(3600)), ProvisionedThroughput: new(int64(290))}
	r := p.disk(d)
	if r.Unpriced || r.State != "unattached" || r.GiB != 100 || math.Abs(r.Hourly-.02328755) > 1e-10 {
		t.Fatal(r)
	}
	d.Users = []string{"vm-a", "vm-b"}
	d.ProvisionedIops = nil
	d.ProvisionedThroughput = nil
	if r = p.disk(d); r.State != "attached" || math.Abs(r.Hourly-.0109589) > 1e-10 {
		t.Fatal(r)
	}
	d.Type = new("pd-balanced")
	if r = p.disk(d); r.Unpriced || math.Abs(r.Hourly-.0136986) > 1e-10 {
		t.Fatal(r)
	}
	d.Region = new("regions/us-central1")
	if !p.disk(d).Unpriced {
		t.Fatal("regional disk must not be billed as zonal")
	}
}

func TestRateLabels(t *testing.T) {
	keys, _ := core.Keys(map[string]string{"owner_key": "contact", "ttl_key": "lifetime"})
	project := inventoryLabels{project: "sample", keys: keys, labels: map[string]string{"contact": "team", "lifetime": "1y"}, created: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	r := project.rate(map[string]string{"contact": " dev "}, "2026-12-01T00:00:00Z")
	if r.Owner != "dev" || r.OwnerFrom != "resource" || r.Project != "" || r.ProjectFrom != "missing" || r.TTL != "1y" || r.TTLFrom != "project" || !r.Anchor.Equal(project.created) {
		t.Fatal(r)
	}
	r = project.rate(map[string]string{"project": "work", "lifetime": "3w"}, "2026-12-01T00:00:00Z")
	if r.Owner != "team" || r.OwnerFrom != "project" || r.Project != "work" || r.TTL != "3w" || r.TTLFrom != "resource" || r.Anchor.Month() != time.December {
		t.Fatal(r)
	}
}
