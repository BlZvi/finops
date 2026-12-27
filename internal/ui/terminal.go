// Package ui provides terminal UI components using pterm.
package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pterm/pterm"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Version is set at build time.
var Version = "dev"

// PrintBanner displays the welcome banner.
func PrintBanner(version string) {
	banner := `
  _____ _       ___              ____            _     _                         _ 
 |  ___(_)_ __ / _ \ _ __  ___  |  _ \  __ _ ___| |__ | |__   ___   __ _ _ __ __| |
 | |_  | | '_ \ | | | '_ \/ __| | | | |/ _` + "`" + ` / __| '_ \| '_ \ / _ \ / _` + "`" + ` | '__/ _` + "`" + ` |
 |  _| | | | | \ |_| | |_) \__ \ | |_| | (_| \__ \ | | | |_) | (_) | (_| | | | (_| |
 |_|   |_|_| |_|\___/| .__/|___/ |____/ \__,_|___/_| |_|_.__/ \___/ \__,_|_|  \__,_|
                     |_|`

	pterm.DefaultCenter.Println(pterm.LightCyan(banner))
	pterm.DefaultCenter.Println(pterm.LightBlue(fmt.Sprintf("Multi-Cloud FinOps Dashboard CLI (v%s)", version)))
	pterm.Println()
}

// PrintCostTable displays the cost dashboard table.
func PrintCostTable(data []core.AccountData, prevDates, currDates string) {
	// Create table header
	tableData := pterm.TableData{
		{"Profile", "Account ID", prevDates, currDates, "% Change", "Top Services", "Budgets", "EC2"},
	}

	for _, d := range data {
		if !d.Success {
			errMsg := "Error"
			if d.Error != nil {
				errMsg = d.Error.Error()
			}
			tableData = append(tableData, []string{
				d.Account.Name,
				d.Account.ID,
				"N/A", "N/A", "N/A",
				pterm.Red(errMsg),
				"N/A", "N/A",
			})
			continue
		}

		// Format percent change with color
		changeStr := "N/A"
		if d.CostData.PercentChange != nil {
			change := *d.CostData.PercentChange
			if change > 0 {
				changeStr = pterm.Red(fmt.Sprintf("+%.1f%%", change))
			} else if change < 0 {
				changeStr = pterm.Green(fmt.Sprintf("%.1f%%", change))
			} else {
				changeStr = "0.0%"
			}
		}

		tableData = append(tableData, []string{
			d.Account.Name,
			d.Account.ID,
			fmt.Sprintf("$%.2f", d.CostData.PreviousPeriodCost),
			fmt.Sprintf("$%.2f", d.CostData.CurrentPeriodCost),
			changeStr,
			formatTopServices(d.CostData.ServiceCosts, 5),
			formatBudgets(d.CostData.Budgets),
			formatComputeSummary(d.ComputeSummary),
		})
	}

	_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
}

// PrintTrendBars displays trend bar charts for each account.
func PrintTrendBars(data []core.AccountData) {
	for _, d := range data {
		if !d.Success || len(d.Trend) == 0 {
			continue
		}

		pterm.Println()
		pterm.DefaultSection.Println(fmt.Sprintf("%s (%s)", d.Account.Name, d.Account.ID))

		// Find max cost for scaling
		maxCost := 0.0
		for _, t := range d.Trend {
			if t.Cost > maxCost {
				maxCost = t.Cost
			}
		}

		// Create bar chart
		bars := make([]pterm.Bar, 0, len(d.Trend))
		for _, t := range d.Trend {
			bars = append(bars, pterm.Bar{
				Label: t.Period,
				Value: int(t.Cost),
			})
		}

		_ = pterm.DefaultBarChart.
			WithHorizontal().
			WithShowValue().
			WithBars(bars).
			Render()
	}
}

// PrintAuditReport displays the audit report in a structured format.
func PrintAuditReport(report *core.AuditReport, accountName string) {
	pterm.Println()
	pterm.DefaultSection.Println(fmt.Sprintf("FinOps Audit Report: %s (%s)", accountName, report.AccountID))

	// Untagged resources
	if len(report.UntaggedResources) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d untagged resources", len(report.UntaggedResources)))

		tableData := pterm.TableData{
			{"Type", "ID", "Name", "Region", "Missing Tags"},
		}
		for _, r := range report.UntaggedResources {
			tableData = append(tableData, []string{
				r.Type,
				r.ID,
				r.Name,
				r.Region,
				strings.Join(r.MissingTags, ", "),
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	} else {
		pterm.Success.Println("No untagged resources found")
	}

	// Stopped instances
	if len(report.StoppedInstances) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d stopped EC2 instances", len(report.StoppedInstances)))

		tableData := pterm.TableData{
			{"Instance ID", "Name", "Type", "Region"},
		}
		for _, i := range report.StoppedInstances {
			tableData = append(tableData, []string{
				i.ID,
				i.Name,
				i.Type,
				i.Region,
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	} else {
		pterm.Success.Println("No stopped EC2 instances found")
	}

	// Unused volumes
	if len(report.UnusedVolumes) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d unattached disks", len(report.UnusedVolumes)))

		tableData := pterm.TableData{
			{"Volume ID", "Region", "Reason"},
		}
		for _, v := range report.UnusedVolumes {
			tableData = append(tableData, []string{
				v.ID,
				v.Region,
				v.Reason,
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	} else if !report.Failed(core.CheckVolumes) {
		pterm.Success.Println("No unattached disks found")
	}
	for _, v := range report.GP2Volumes {
		pterm.Warning.Println(fmt.Sprintf("%s (%s) - %s", v.ID, v.Region, v.Reason))
	}

	// Unused EIPs
	if len(report.UnusedIPs) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d unassociated public IPs", len(report.UnusedIPs)))

		tableData := pterm.TableData{
			{"Allocation ID", "Region", "Reason"},
		}
		for _, e := range report.UnusedIPs {
			tableData = append(tableData, []string{
				e.ID,
				e.Region,
				e.Reason,
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	} else if !report.Failed(core.CheckIPs) {
		pterm.Success.Println("No unassociated public IPs found")
	}

	// Idle NAT Gateways
	if len(report.IdleNATGateways) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d idle/low-traffic NAT Gateways", len(report.IdleNATGateways)))

		tableData := pterm.TableData{
			{"ID", "Region", "State", "Est. Monthly Cost"},
		}
		for _, n := range report.IdleNATGateways {
			tableData = append(tableData, []string{
				n.ID,
				n.Region,
				n.State,
				fmt.Sprintf("$%.2f", n.PotentialSavings),
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	}

	// Old Snapshots
	if len(report.OldSnapshots) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d old EBS Snapshots (>90 days)", len(report.OldSnapshots)))

		tableData := pterm.TableData{
			{"ID", "Region", "Size (GB)", "Age (Days)", "Est. Monthly Cost"},
		}
		for _, s := range report.OldSnapshots {
			tableData = append(tableData, []string{
				s.ID,
				s.Region,
				fmt.Sprintf("%d", s.VolumeSize),
				fmt.Sprintf("%d", s.Age),
				fmt.Sprintf("$%.2f", s.Cost),
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	}

	// Idle RDS Instances
	if len(report.IdleRDSInstances) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d stopped/idle RDS instances", len(report.IdleRDSInstances)))

		tableData := pterm.TableData{
			{"ID", "Region", "Engine", "Class", "Status"},
		}
		for _, r := range report.IdleRDSInstances {
			tableData = append(tableData, []string{
				r.ID,
				r.Region,
				r.Engine,
				r.InstanceClass,
				r.Status,
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	}

	// Over-provisioned ECS
	if len(report.OverProvisionedECS) > 0 {
		pterm.Warning.Println(fmt.Sprintf("Found %d potentially over-provisioned ECS services", len(report.OverProvisionedECS)))

		tableData := pterm.TableData{
			{"Cluster", "Service", "Region", "Desired/Running", "Recommendation"},
		}
		for _, e := range report.OverProvisionedECS {
			tableData = append(tableData, []string{
				e.ClusterName,
				e.ServiceName,
				e.Region,
				fmt.Sprintf("%d/%d", e.DesiredCount, e.RunningCount),
				e.Recommendation,
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
		pterm.Println()
	}

	for _, e := range report.Errors {
		pterm.Warning.Println(strings.TrimSpace(fmt.Sprintf("Check %s incomplete %s", e.Check, e.Region)) + ": " + e.Message)
	}

	// Budget alerts
	if len(report.BudgetAlerts) > 0 {
		pterm.Error.Println(fmt.Sprintf("%d budget(s) exceeded!", len(report.BudgetAlerts)))

		tableData := pterm.TableData{
			{"Budget Name", "Limit", "Actual", "Overage"},
		}
		for _, b := range report.BudgetAlerts {
			overage := b.Actual - b.Limit
			tableData = append(tableData, []string{
				b.Name,
				fmt.Sprintf("$%.2f", b.Limit),
				fmt.Sprintf("$%.2f", b.Actual),
				pterm.Red(fmt.Sprintf("+$%.2f", overage)),
			})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(tableData).Render()
	} else {
		pterm.Success.Println("All budgets within limits")
	}
}

// ShowSpinner creates and starts a spinner with the given message.
func ShowSpinner(message string) (*pterm.SpinnerPrinter, error) {
	return pterm.DefaultSpinner.Start(message)
}

// Helper functions

func formatTopServices(services []core.ServiceCost, limit int) string {
	// Sort by cost descending
	sorted := make([]core.ServiceCost, len(services))
	copy(sorted, services)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Cost > sorted[j].Cost
	})

	var lines []string
	for i, s := range sorted {
		if i >= limit {
			break
		}
		lines = append(lines, fmt.Sprintf("%s: $%.2f", s.ServiceName, s.Cost))
	}
	return strings.Join(lines, "\n")
}

func formatBudgets(budgets []core.Budget) string {
	if len(budgets) == 0 {
		return "No budgets"
	}

	var lines []string
	for _, b := range budgets {
		status := pterm.Green("OK")
		if b.Actual > b.Limit {
			status = pterm.Red("EXCEEDED")
		} else if b.Actual > b.Limit*0.8 {
			status = pterm.Yellow("WARNING")
		}
		lines = append(lines, fmt.Sprintf("%s: $%.0f/$%.0f %s", b.Name, b.Actual, b.Limit, status))
	}
	return strings.Join(lines, "\n")
}

func formatComputeSummary(summary *core.ComputeInstanceSummary) string {
	if summary == nil {
		return "N/A"
	}

	var parts []string
	if summary.Running > 0 {
		parts = append(parts, pterm.Green(fmt.Sprintf("Running: %d", summary.Running)))
	}
	if summary.Stopped > 0 {
		parts = append(parts, pterm.Yellow(fmt.Sprintf("Stopped: %d", summary.Stopped)))
	}
	if summary.Terminated > 0 {
		parts = append(parts, pterm.Gray(fmt.Sprintf("Terminated: %d", summary.Terminated)))
	}
	if summary.Other > 0 {
		parts = append(parts, fmt.Sprintf("Other: %d", summary.Other))
	}

	if len(parts) == 0 {
		return "No instances"
	}
	return strings.Join(parts, "\n")
}
