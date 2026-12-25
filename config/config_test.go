package config

import (
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/connect"
)

func TestAllocationExample(t *testing.T) {
	c, err := LoadConfig("../examples/allocation.toml")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	readers, err := connect.ManagedAllocations("billing", c.Connections)
	if err != nil || len(readers) != 3 {
		t.Fatalf("got %d readers: %v", len(readers), err)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := LoadConfig("../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Connections) < 15 || c.SyncSchedule != "0 */6 * * *" || c.AI.Provider != "openai" || len(c.Notify) != 1 {
		t.Fatalf("%d conns, %q, %+v", len(c.Connections), c.SyncSchedule, c.AI)
	}
	for _, f := range c.Connections {
		if f.Name == "aws-org" && f.Params["base_method"] != "profile" {
			t.Fatal("params not parsed")
		}
	}
}

func TestCostMetricDefaultsAndValidation(t *testing.T) {
	c := &Config{}
	c.ApplyDefaults()
	if c.CostMetric != "amortized" {
		t.Fatalf("default metric %q", c.CostMetric)
	}
	c.CostMetric = "blended"
	if err := c.Validate(); err == nil {
		t.Fatal("invalid cost_metric accepted")
	}
	c.CostMetric = "actual"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSlowSyncIntervalValidation(t *testing.T) {
	c := &Config{}
	c.ApplyDefaults()
	if c.SlowSyncInterval != "23h" || c.CERequestsPerSecond != 5 {
		t.Fatalf("defaults: %q %v", c.SlowSyncInterval, c.CERequestsPerSecond)
	}
	for _, bad := range []string{"soon", "5m"} {
		c.SlowSyncInterval = bad
		if err := c.Validate(); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	c.SlowSyncInterval = "12h"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStaleAfterValidation(t *testing.T) {
	c := &Config{}
	c.ApplyDefaults()
	for _, bad := range []string{"later", "1m"} {
		c.StaleAfter = bad
		if err := c.Validate(); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	c.StaleAfter = "13h"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestExampleConfigSettings(t *testing.T) {
	c, err := LoadConfig("../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("example config does not validate: %v", err)
	}
	if c.CostMetric != "amortized" || c.SlowSyncInterval != "23h" || c.CERequestsPerSecond != 5 {
		t.Fatalf("%q %q %v", c.CostMetric, c.SlowSyncInterval, c.CERequestsPerSecond)
	}
}
