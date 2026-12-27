package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/ci"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
)

func ciCmd() *cobra.Command {
	var plan, inventory, rates, policy string
	var check bool
	var maxUSD float64
	var o ci.Options
	c := &cobra.Command{Use: "ci", Short: "Estimate a Terraform plan or tagged pipeline run offline and check cost and policy limits", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if (plan == "") == (inventory == "") {
			return fmt.Errorf("choose either --plan or --inventory")
		}
		if plan != "" && (o.RunID != "" || o.Pipeline != "") {
			return fmt.Errorf("--run-id and --pipeline require --inventory")
		}
		if inventory != "" && (o.Account != "" || o.Location != "") {
			return fmt.Errorf("--account and --location are Terraform overrides")
		}
		if rates != "" {
			if err := strictJSON(rates, &o.Rates); err != nil {
				return fmt.Errorf("rate catalog: %w", err)
			}
		}
		if policy != "" {
			var p *insights.Policy
			if err := strictJSON(policy, &p); err != nil {
				return err
			}
			if p == nil {
				return fmt.Errorf("expected a policy JSON object")
			}
			o.Policy = *p
		}
		if cmd.Flags().Changed("max-usd") {
			o.MaxUSD = &maxUSD
		}
		var report ci.Report
		var err error
		if plan != "" {
			reader := cmd.InOrStdin()
			if plan != "-" {
				f, openErr := os.Open(plan)
				if openErr != nil {
					return openErr
				}
				defer func() { _ = f.Close() }()
				reader = f
			}
			report, err = o.Plan(reader, time.Now().UTC().Truncate(time.Second))
		} else {
			var snapshot fleet.Snapshot
			if err := readJSON(inventory, &snapshot); err != nil {
				return fmt.Errorf("inventory snapshot: %w", err)
			}
			report, err = o.Run(snapshot)
		}
		if err != nil {
			return err
		}
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
			return err
		}
		if report.BudgetStatus == "exceeded" || report.BudgetStatus == "incomplete" {
			return fmt.Errorf("CI cost limit check failed (%s)", report.BudgetStatus)
		}
		if check && !report.Passed {
			return fmt.Errorf("CI check failed, review policy issues and unpriced or unsupported items")
		}
		return nil
	}}
	f := c.Flags()
	f.StringVar(&plan, "plan", "", "terraform show -json plan file, or - for stdin")
	f.StringVar(&inventory, "inventory", "", "local finops inventory snapshot for a tagged run")
	f.StringVar(&o.RunID, "run-id", "", "exact run_id tag on inventory resources")
	f.StringVar(&o.Pipeline, "pipeline", "", "exact pipeline tag on inventory resources")
	f.StringVar(&o.Account, "account", "", "override the account, project or subscription for this plan")
	f.StringVar(&o.Location, "location", "", "override every plan location for rate lookup")
	f.StringVar(&rates, "rates", "", "JSON array of exact fleet SKU rates in USD")
	f.StringVar(&policy, "policy", "", "JSON policy for required tags and expiry limits")
	f.StringVar(&o.Range, "range", "24h", "estimate horizon, e.g. 6h, 7d or 1mo")
	f.Float64Var(&maxUSD, "max-usd", 0, "require complete post-change pricing at or below this full-run USD amount")
	f.BoolVar(&check, "check", false, "fail on policy issues, missing rates or unsupported resources")
	return c
}
