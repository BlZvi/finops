package gcp

import (
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAllocationQuery(t *testing.T) {
	keys := core.AllocationKeys{Owner: "Owner", Project: "project", TTL: "expires"}
	from := time.Now()
	if _, err := allocationQuery("", []string{"p"}, "", from, from, keys); err != ErrNoBillingTable {
		t.Fatal(err)
	}
	if _, err := allocationQuery("x` WHERE true", []string{"p"}, "", from, from, keys); err == nil {
		t.Fatal("unsafe table")
	}
	cfg, err := allocationQuery("shared.dataset.table", []string{"source"}, "", from, from, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"project.id IN UNNEST(@projects)", "UNNEST(credits)", "UNNEST(labels)", "UNNEST(tags)", "UNNEST(project.labels)", "GROUP BY 1,2,3,4,5,6,7"} {
		if !strings.Contains(cfg.Q, s) {
			t.Fatal(cfg.Q)
		}
	}
	if cfg.Parameters[0].Value.([]string)[0] != "source" || cfg.Parameters[5].Value != "expires" {
		t.Fatal(cfg.Parameters)
	}
	p := NewProviderWithOptions("source", nil, "shared.dataset.table")
	p.SetJobProject("central")
	if p.projectID != "source" || p.jobProject != "central" {
		t.Fatal(p)
	}
}
