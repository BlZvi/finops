package ci

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
)

func TestPlanCloudClassesAndPolicy(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	const plan = `{"format_version":"1.2","variables":{"password":{"value":"TOP_SECRET"}},"resource_changes":[
	{"mode":"data","type":"aws_ami","address":"data.aws_ami.os","change":{"actions":["read"]}},
	{"mode":"managed","type":"azurerm_linux_virtual_machine","address":"azurerm_linux_virtual_machine.host","change":{"actions":["create"],"after":{"location":"eastus","size":"Standard_D2s_v5","admin_password":"TOP_SECRET","tags":{"owner":"TOP_SECRET","project":"test","ttl":"3h"},"os_disk":[{"disk_size_gb":128,"storage_account_type":"Premium_LRS"}]}}},
	{"mode":"managed","type":"azurerm_managed_disk","address":"azurerm_managed_disk.old","change":{"actions":["delete"],"before":{"location":"eastus","disk_size_gb":128,"storage_account_type":"Premium_LRS"}}},
	{"mode":"managed","type":"google_compute_instance","address":"google_compute_instance.vm[\"TOP_SECRET\"]","change":{"actions":["create"],"after":{"zone":"us-central1-b","machine_type":"zones/us-central1-b/machineTypes/n2-standard-2","labels":{"owner":"qa","project":"test","ttl":"8h"},"boot_disk":[{"initialize_params":[{"type":"pd-balanced","size":40}]}]}}},
	{"mode":"managed","type":"google_compute_disk","address":"google_compute_disk.vol","change":{"actions":["update"],"before":{"zone":"us-central1-b","type":"pd-balanced","size":10},"after":{"zone":"us-central1-b","type":"pd-balanced","size":20}}}
	]}`
	o := Options{Account: "sandbox", Range: "4h", Rates: []fleet.SKU{
		{Cloud: "azure", Kind: "VM", Class: "Standard_D2s_v5/Regular/Linux", Location: "eastus", Hourly: fleet.USD(1), Source: "mock"},
		{Cloud: "azure", Kind: "Disk", Class: "Premium_LRS/128-GiB", Location: "eastus", Hourly: fleet.USD(0.5), Source: "mock"},
		{Cloud: "gcp", Kind: "VM", Class: "n2-standard-2", Location: "us-central1-b", Hourly: fleet.USD(2), Discount: 50, Source: "mock"},
		{Cloud: "gcp", Kind: "Disk", Class: "pd-balanced", Location: "us-central1-b", Hourly: fleet.USD(0), PerGiB: 0.01, Source: "mock"},
	}, Policy: insights.Policy{Accounts: map[string]insights.Rule{"sandbox": {MaxTTLHours: 4}}}}
	r, err := o.Plan(strings.NewReader(plan), now)
	if err != nil || r.Passed || r.PolicyViolations != 2 || len(r.After.Items) != 5 || r.After.KnownRun != 12.4 || r.Before.KnownRun != 2.4 || r.Change == nil || *r.Change != 10 {
		t.Fatal(r, err)
	}
	out, _ := json.Marshal(r)
	if strings.Contains(string(out), "TOP_SECRET") || !strings.Contains(string(out), "Lifetime exceeds 4h") {
		t.Fatal("report must hide values and return policy reasons")
	}
}

func TestPlanMissingOrUnsupported(t *testing.T) {
	const plan = `{"format_version":"1.2","resource_changes":[
	{"mode":"managed","type":"aws_instance","address":"aws_instance.unknown","change":{"actions":["create"],"after":{},"after_unknown":{"instance_type":true}}},
	{"mode":"managed","type":"aws_db_instance","address":"aws_db_instance.main","change":{"actions":["create"],"after":{}}}
	]}`
	o := Options{Account: "sandbox", Location: "us-west-2", Range: "6h"}
	r, err := o.Plan(strings.NewReader(plan), time.Now())
	if err != nil || r.Passed || r.Change != nil || r.After.Unpriced != 1 || len(r.After.Unsupported) != 1 || r.After.Items[0].Run != nil {
		t.Fatal(r, err)
	}
	for _, invalid := range []string{"{}", plan + `{}`, strings.Replace(plan, `"1.2"`, `"2.0"`, 1), strings.Replace(plan, `"resource_changes"`, `"complete":false,"resource_changes"`, 1), strings.Replace(plan, `["create"]`, `["delete"]`, 1)} {
		if _, err := o.Plan(strings.NewReader(invalid), time.Now()); err == nil {
			t.Fatal("accepted an invalid plan")
		}
	}
}
