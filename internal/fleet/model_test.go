package fleet

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestInventorySavings(t *testing.T) {
	s := Snapshot{AsOf: time.Now().UTC(), Source: "test", Resources: []Resource{
		{ID: "ip", Account: "sub", Cloud: "azure", Kind: "IP", State: "unattached", Class: "public-ip"},
		{ID: "disk", Account: "a", Cloud: "aws", Kind: "Disk", Class: "gp2/6000-iops", Location: "us-east-1", GiB: 2000, State: "attached", Hourly: USD(0.25), Tags: map[string]string{"env": "dev", "protected": "false"}},
	}}
	if err := s.Prepare([]SKU{{Cloud: "azure", Kind: "IP", Class: "public-ip", Source: "test", Hourly: USD(.01)}}); err != nil {
		t.Fatal(err)
	}
	_, rows, err := s.Analyze("1mo", 0, nil)
	byID := map[string]Row{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	ip, disk := byID["ip"], byID["disk"]
	if err != nil || ip.MonthlySaving == nil || *ip.MonthlySaving != 7.30 || disk.MonthlySaving == nil || *disk.MonthlySaving != 20 {
		t.Fatal(rows, err)
	}
	if reason, saving := GP3Review(200, true); reason != "" || saving != nil {
		t.Error("unprofitable gp3 move suggested")
	}
	if reason, saving := GP3Review(2000, false); reason == "" || saving != nil {
		t.Error("US estimate applied outside region")
	}
	if *disk.Optimized != *disk.Run || *disk.Run <= 0 {
		t.Error("migration would erase the cost of an attached disk")
	}
}

func TestTagResolutionAndGuards(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	s := Demo(now)
	if err := s.Prepare(nil); err != nil {
		t.Fatal(err)
	}
	_, rs, err := s.Analyze("1mo", 0, map[string]string{"id": s.Resources[0].ID})
	if err != nil || len(rs) != 1 || len(rs[0].Blocked) != 0 || rs[0].Status != "expired" || *rs[0].Planned != 0 {
		t.Fatalf("%+v %v", rs, err)
	}
	for _, tc := range []struct{ key, val string }{
		{"env", "prod"}, {"protected", "true"}, {"on_expiry", "notify"}, {"managed-by", "tf"}, {"uc-ttl", "1y"}, {"owner", "another"}, {"ttl", "invalid"}, {"expires_at", "3d"},
	} {
		demo := Demo(now)
		r := demo.Resources[0]
		r.Tags[tc.key] = tc.val
		_, out, _ := demo.Analyze("24h", 0, map[string]string{"id": r.ID})
		if len(out[0].Blocked) == 0 {
			t.Errorf("accepted %+v", tc)
		}
	}
	delete(s.Resources[0].Tags, "Owner")
	_, rs, _ = s.Analyze("1h", 0, map[string]string{"id": s.Resources[0].ID})
	if len(rs[0].Blocked) == 0 || rs[0].Sources["owner"] != "inherited:owner" {
		t.Fatal("inherited tags must not grant stop")
	}
}
func TestPricingAndSchedules(t *testing.T) {
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC) // Friday
	s := Snapshot{AsOf: now, Source: "test", Resources: []Resource{
		{ID: "a", Account: "a", Kind: "VM", Cloud: "aws", State: "stopped", Hourly: USD(2)},
		{ID: "b", Account: "b", Kind: "VM", Cloud: "azure", State: "stopped", Hourly: USD(2)},
		{ID: "c", Account: "b", Kind: "VM", Cloud: "azure", State: "deallocated", Hourly: USD(2)},
		{ID: "d", Account: "b", Kind: "Disk", Cloud: "azure", State: "unattached", Location: "eastus", Class: "disk", GiB: 20},
		{ID: "e", Account: "a", Kind: "VM", Cloud: "aws", State: "running", Hourly: USD(1), Tags: map[string]string{"schedule": "business-hours", "ttl": "96h"}, Created: now},
		{ID: "f", Account: "a", Kind: "VM", Cloud: "aws", State: "running"},
	}}
	if err := s.Prepare([]SKU{{Cloud: "azure", Location: "eastus", Class: "disk", Kind: "Disk", Hourly: USD(0), PerGiB: .01, Discount: 50, Source: "test"}}); err != nil {
		t.Fatal(err)
	}
	f, _, err := s.Analyze("1w", 1, nil)
	if err != nil || f.Unpriced != 1 || math.Abs(f.Run-3.1*168) > 1e-5 || math.Abs(f.Planned-2.1*168-16) > 1e-5 || f.BudgetAt != nil {
		t.Fatalf("%+v %v", f, err)
	}
	f, _, _ = s.Analyze("1d", 21, map[string]string{"account": "b"})
	if f.BudgetAt == nil || !f.BudgetAt.Equal(now.Add(10*time.Hour)) || f.Coverage["ttl"].Missing != 3 {
		t.Fatalf("%+v", f)
	}
}
func TestKubernetesAttribution(t *testing.T) {
	s := Demo(time.Now())
	if err := s.Prepare(nil); err != nil {
		t.Fatal(err)
	}
	_, rs, _ := s.Analyze("1d", 0, nil)
	k := s.Kubernetes(rs, nil)
	if math.Abs(k.Allocated-.30*k.NodeCost) > 1e-6 || math.Abs(k.Unallocated-.7*k.NodeCost) > 1e-6 {
		t.Fatalf("%+v", k)
	}
	s.Pods[0].CPU = USD(1.2)
	if err := s.Prepare(nil); err == nil {
		t.Fatal("over-allocation allowed")
	}
}
func TestBillingFile(t *testing.T) {
	f := `ChargePeriodStart,SubAccountId,ProviderName,BillingCurrency,BilledCost,EffectiveCost,ServiceName,Tags
2026-12-23T23:30:00-02:00,example,Amazon Web Services,USD,10.25,17,Amazon EC2,"{""user:Owner"":""bob"",""user:Project"":""lab""}"
2026-12-22,sub,Microsoft Azure,EUR,-2,0,VM,"{""created-by"":""alice"",""ttl"":""14d""}"`
	rows, err := BillingFile(strings.NewReader(f))
	if err != nil || len(rows) != 2 || rows[0].Day.Day() != 24 || rows[0].Cost != 10.25 || rows[0].Service != "Amazon EC2" || rows[0].Owner != "bob" || rows[1].Cost != -2 || rows[1].Owner != "alice" || rows[1].Cloud != "azure" || rows[1].TTL != "14d" {
		t.Fatalf("%+v %v", rows, err)
	}
	if _, err := BillingFile(strings.NewReader(strings.Replace(f, "BilledCost", "somethingelse", 1))); err == nil {
		t.Fatal("missing billed cost accepted")
	}
}
