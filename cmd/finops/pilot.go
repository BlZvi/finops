package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/config"
	"github.com/BlZvi/finops-dashboard/internal/collector"
	"github.com/BlZvi/finops-dashboard/internal/pilot"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func managedPlan(cfg *config.Config, worker string) (*pilot.Plan, error) {
	if _, err := collector.DefaultStaleAfter(cfg.SyncSchedule); err != nil {
		return nil, err
	}
	var schedules []string
	if cfg.SlackBot.Channel != "" {
		schedules = append(schedules, cfg.SlackBot.ReportSchedule)
		if cfg.SlackBot.OwnerReminders {
			schedules = append(schedules, cfg.SlackBot.ReminderSchedule)
		}
	}
	for _, s := range schedules {
		if _, err := cron.ParseStandard(s); err != nil {
			return nil, fmt.Errorf("invalid schedule %q: %w", s, err)
		}
	}
	p, err := pilot.New(worker, cfg.Connections, cfg.InventoryRates)
	if err != nil {
		return nil, err
	}
	if cfg.SlackBot.Inventory == "managed" && !p.HasInventory() {
		return nil, fmt.Errorf("slack_bot.inventory = managed requires an enabled inventory source")
	}
	return p, nil
}

func pilotCmd() *cobra.Command {
	var worker string
	root := &cobra.Command{Use: "pilot", Short: "Validate a managed multi-account deployment offline"}
	check := &cobra.Command{Use: "check", Short: "Check billing sources, inventory scope and schedules without cloud calls or a database", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if configFile == "" {
			return fmt.Errorf("supply --config-file for the managed billing worker")
		}
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		plan, err := managedPlan(cfg, worker)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			*pilot.Plan
			InitialDays  int    `json:"initialBillingDays"`
			Schedule     string `json:"syncSchedule"`
			SlowInterval string `json:"slowSyncInterval"`
		}{plan, cfg.InitialBillingDays, cfg.SyncSchedule, cfg.SlowSyncInterval})
	}}
	check.Flags().StringVar(&worker, "worker", "billing", "named billing worker")
	root.AddCommand(check)
	return root
}

func readiness(plan *pilot.Plan, st *store.Store, stale time.Duration, private bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result, err := plan.Readiness(ctx, st, time.Now().UTC(), stale)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		ok := err == nil && result.Ready
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if private || err != nil {
			_ = json.NewEncoder(w).Encode(map[string]bool{"ready": ok})
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}
}
