package connect

import "testing"

func TestManagedAllocations(t *testing.T) {
	g := SpecFile{Cloud: "gcp", Name: "export", Worker: "billing", Method: "adc", Params: map[string]string{"billing_mode": "allocation", "project_id": "p", "job_project": "host", "billing_export_table": "a.b.c"}}
	aws := SpecFile{Cloud: "aws", Name: "aws", Worker: "billing", Method: "gcp_federation", Params: map[string]string{"billing_mode": "allocation", "role_arn": "arn", "audience": "arn"}}
	az := SpecFile{Cloud: "azure", Name: "azure", Worker: "billing", Method: "federated_gcp", Params: map[string]string{"billing_mode": "allocation", "client_id": "c", "tenant_id": "t", "subscription_id": "s"}}
	got, err := ManagedAllocations("billing", []SpecFile{g, aws, az})
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	for _, c := range got {
		if c.Mode != "read" || c.Secret != "" || c.Worker != "billing" {
			t.Fatal(c)
		}
	}
	if _, err := ManagedAllocations("billing", []SpecFile{g, g}); err == nil {
		t.Fatal("duplicate name")
	}
	if _, err := ManagedAllocations("other", []SpecFile{g}); err == nil {
		t.Fatal("wrong worker")
	}
	g.Mode = "write"
	if _, err := ManagedAllocations("billing", []SpecFile{g}); err == nil {
		t.Fatal("write mode")
	}
	g.Mode = "read"
	g.Params["ttl_key"] = "Owner"
	if _, err := ManagedAllocations("billing", []SpecFile{g}); err == nil {
		t.Fatal("duplicate tag keys")
	}
}
