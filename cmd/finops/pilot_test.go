package main

import (
	"path/filepath"
	"testing"

	"github.com/BlZvi/finops-dashboard/config"
)

func TestPilotExample(t *testing.T) {
	cfg, err := config.LoadConfig(filepath.Join("..", "..", "examples", "pilot.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	plan, err := managedPlan(cfg, "billing")
	if err != nil || !plan.HasInventory() || len(plan.Targets) != 4 || cfg.InitialBillingDays != 7 {
		t.Fatal(plan, err)
	}
	if plan.Targets[0].Cloud != "aws" || len(plan.Targets[0].Regions) != 2 || !plan.Targets[1].IPs || !plan.Targets[2].Inventory || plan.Targets[3].Inventory {
		t.Fatal(plan.Targets)
	}
	cfg.InitialBillingDays = 366
	if err := cfg.Validate(); err == nil {
		t.Fatal("unbounded first sync")
	}
	cfg.InitialBillingDays = 7
	cfg.SyncSchedule = "0 0 31 2 *"
	if _, err := managedPlan(cfg, "billing"); err == nil {
		t.Fatal("schedule without an occurrence")
	}
	cfg.SyncSchedule = "0 */6 * * *"
	cfg.SlackBot.Inventory = "managed"
	cfg.Connections = cfg.Connections[1:2]
	if _, err := managedPlan(cfg, "billing"); err == nil {
		t.Fatal("managed notices without inventory")
	}
}
