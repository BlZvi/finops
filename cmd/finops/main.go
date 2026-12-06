/*
FinOps Dashboard - Multi-Cloud Cost Monitoring CLI

A command-line tool for AWS, Azure, and GCP cost monitoring and FinOps auditing.

Usage:

	finops [flags]

Examples:

	# Use default AWS profile
	finops

	# Use specific AWS profiles
	finops --profiles dev prod

	# View 6-month cost trend
	finops --all --trend

	# Run FinOps audit
	finops -p prod -r us-east-1 --audit

	# Export to PDF and send to Slack
	finops --all --report-name monthly_report --report-type pdf --slack "#finops-reports"
*/
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
	"github.com/BlZvi/finops-dashboard/internal/providers/azure"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
	"github.com/BlZvi/finops-dashboard/internal/ui"
)

// Version is set at build time via ldflags.
var Version = "dev"

// CLI flags
var (
	// Profile/account selection
	profiles []string
	regions  []string
	useAll   bool
	combine  bool

	// Filtering
	timeRange int
	tags      []string

	// Mode
	trend bool
	audit bool

	// Export
	reportName   string
	reportType   []string
	outputDir    string
	s3Bucket     string
	s3Prefix     string
	s3Profile    string
	slackChannel string

	// Multi-cloud / auth
	cloud            string
	roleARNs         []string
	webIdentityToken string
	configFile       string

	// Azure-specific
	azureSubscriptionID string
	azureTenantID       string

	// GCP-specific
	gcpProjectID string
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "finops",
		Short: "Multi-cloud FinOps Dashboard",
		Long: `A CLI tool for AWS, Azure, and GCP cost monitoring and FinOps auditing.

Provides cost analysis, budget tracking, resource auditing, and trend visualization
directly in your terminal. Supports exporting to CSV, JSON, PDF, S3, and Slack.`,
		RunE:         runDashboard,
		SilenceUsage: true,
	}

	// Profile/account flags
	rootCmd.Flags().StringSliceVarP(&profiles, "profiles", "p", nil, "AWS profiles to use (space-separated)")
	rootCmd.Flags().StringSliceVarP(&regions, "regions", "r", nil, "Regions to check for resources (space-separated)")
	rootCmd.Flags().BoolVarP(&useAll, "all", "a", false, "Use all available AWS profiles")
	rootCmd.Flags().BoolVarP(&combine, "combine", "c", false, "Combine profiles from the same AWS account")

	// Filtering flags
	rootCmd.Flags().IntVarP(&timeRange, "time-range", "t", 0, "Time range in days (0 = current month)")
	rootCmd.Flags().StringSliceVarP(&tags, "tag", "g", nil, "Filter by tags (Key=Value format)")

	// Mode flags
	rootCmd.Flags().BoolVar(&trend, "trend", false, "Show 6-month cost trend with bar charts")
	rootCmd.Flags().BoolVar(&audit, "audit", false, "Run FinOps audit (untagged resources, stopped instances, etc.)")

	// Export flags
	rootCmd.Flags().StringVarP(&reportName, "report-name", "n", "", "Report file name (without extension)")
	rootCmd.Flags().StringSliceVarP(&reportType, "report-type", "y", []string{"csv"}, "Report types: csv, json, pdf")
	rootCmd.Flags().StringVarP(&outputDir, "dir", "d", ".", "Output directory for reports")
	rootCmd.Flags().StringVar(&s3Bucket, "s3-bucket", "", "S3 bucket for report upload")
	rootCmd.Flags().StringVar(&s3Prefix, "s3-prefix", "", "S3 key prefix for reports")
	rootCmd.Flags().StringVar(&s3Profile, "s3-profile", "", "AWS profile for S3 uploads")
	rootCmd.Flags().StringVar(&slackChannel, "slack", "", "Slack channel for report delivery")

	// Multi-cloud / auth flags
	rootCmd.Flags().StringVar(&cloud, "cloud", "aws", "Cloud provider: aws, azure, gcp, or all")
	rootCmd.Flags().StringSliceVar(&roleARNs, "role-arns", nil, "Role ARNs for cross-account access")
	rootCmd.Flags().StringVar(&webIdentityToken, "web-identity-token-file", "", "Web identity token file for K8s auth")

	// Azure-specific flags
	rootCmd.Flags().StringVar(&azureSubscriptionID, "azure-subscription", "", "Azure subscription ID")
	rootCmd.Flags().StringVar(&azureTenantID, "azure-tenant", "", "Azure tenant ID")

	// GCP-specific flags
	rootCmd.Flags().StringVar(&gcpProjectID, "gcp-project", "", "GCP project ID")

	// Platform commands (store, collector, rules, notify, AI, IAM)
	rootCmd.AddCommand(platformCommands()...)
	rootCmd.PersistentFlags().StringVarP(&configFile, "config-file", "C", "", "Path to config file (TOML, YAML, or JSON)")
	rootCmd.PersistentPreRunE = applyConfigFile

	// Version command
	rootCmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("finops version %s\n", Version)
		},
	})

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func runDashboard(cmd *cobra.Command, args []string) error {
	// Setup context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle interrupt signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	// Print banner
	ui.PrintBanner(Version)

	// Route based on cloud provider
	switch cloud {
	case "azure":
		return runAzureDashboard(ctx)
	case "gcp":
		return runGCPDashboard(ctx)
	case "all":
		return runMultiCloudDashboard(ctx)
	default: // aws
		// Determine which profiles to use
		profilesToUse, err := resolveProfiles()
		if err != nil {
			return fmt.Errorf("failed to resolve profiles: %w", err)
		}

		if len(profilesToUse) == 0 {
			return fmt.Errorf("no AWS profiles found")
		}

		// Run appropriate mode
		switch {
		case audit:
			return runAuditMode(ctx, profilesToUse)
		case trend:
			return runTrendMode(ctx, profilesToUse)
		default:
			return runCostDashboard(ctx, profilesToUse)
		}
	}
}

func resolveProfiles() ([]string, error) {
	if useAll {
		return aws.GetAvailableProfiles()
	}

	if len(profiles) > 0 {
		return profiles, nil
	}

	// Default to "default" profile
	return []string{"default"}, nil
}

func runCostDashboard(ctx context.Context, profilesToUse []string) error {
	spinner, _ := ui.ShowSpinner("Fetching cost data...")

	var results []core.AccountData

	for _, profile := range profilesToUse {
		select {
		case <-ctx.Done():
			spinner.Fail("Cancelled")
			return ctx.Err()
		default:
		}

		provider, err := aws.NewProvider(ctx, aws.AuthConfig{
			Profile:              profile,
			RoleARN:              getProfileRoleARN(profile),
			WebIdentityTokenFile: webIdentityToken,
		})
		if err != nil {
			results = append(results, core.AccountData{
				Account: core.Account{Name: profile, Cloud: core.CloudAWS},
				Success: false,
				Error:   err,
			})
			continue
		}

		accounts, err := provider.GetAccounts(ctx)
		if err != nil {
			results = append(results, core.AccountData{
				Account: core.Account{Name: profile, Cloud: core.CloudAWS},
				Success: false,
				Error:   err,
			})
			continue
		}

		for _, account := range accounts {
			// Parse tags
			tagMap := parseTags(tags)

			// Get cost data
			costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
				Tags:      tagMap,
				TimeRange: core.TimeRange{Days: timeRange},
			})
			if err != nil {
				results = append(results, core.AccountData{
					Account: account,
					Success: false,
					Error:   err,
				})
				continue
			}

			// Get compute summary
			computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)

			// Get budgets and add to cost data
			budgets, _ := provider.GetBudgets(ctx, account.ID)
			costData.Budgets = budgets

			results = append(results, core.AccountData{
				Account:        account,
				CostData:       *costData,
				ComputeSummary: computeSummary,
				Success:        true,
			})
		}
	}

	spinner.Success("Cost data fetched")

	// Display results
	prevDates := formatDateRange(results)
	currDates := "Current Period"
	ui.PrintCostTable(results, prevDates, currDates)

	if slackChannel != "" {
		var sb strings.Builder
		for _, r := range results {
			if r.Success {
				fmt.Fprintf(&sb, "%s %s: %.2f %s\n", r.Account.Cloud, r.Account.Name, r.CostData.CurrentPeriodCost, r.CostData.Currency)
			}
		}
		if err := slackViaNotify(ctx, slackChannel, notify.Event{Type: notify.ReportWritten, Title: "FinOps cost summary", Text: sb.String()}); err != nil {
			return fmt.Errorf("slack: %w", err)
		}
	}

	return nil
}

func runTrendMode(ctx context.Context, profilesToUse []string) error {
	spinner, _ := ui.ShowSpinner("Fetching cost trends...")

	var results []core.AccountData

	for _, profile := range profilesToUse {
		select {
		case <-ctx.Done():
			spinner.Fail("Cancelled")
			return ctx.Err()
		default:
		}

		provider, err := aws.NewProvider(ctx, aws.AuthConfig{
			Profile:              profile,
			RoleARN:              getProfileRoleARN(profile),
			WebIdentityTokenFile: webIdentityToken,
		})
		if err != nil {
			continue
		}

		accounts, err := provider.GetAccounts(ctx)
		if err != nil {
			continue
		}

		for _, account := range accounts {
			tagMap := parseTags(tags)
			trend, err := provider.GetTrend(ctx, account.ID, 6, tagMap)
			if err != nil {
				continue
			}

			results = append(results, core.AccountData{
				Account: account,
				Trend:   trend,
				Success: true,
			})
		}
	}

	spinner.Success("Trend data fetched")

	// Display trend bars
	ui.PrintTrendBars(results)

	return nil
}

func runAuditMode(ctx context.Context, profilesToUse []string) error {
	spinner, _ := ui.ShowSpinner("Running FinOps audit...")

	for _, profile := range profilesToUse {
		select {
		case <-ctx.Done():
			spinner.Fail("Cancelled")
			return ctx.Err()
		default:
		}

		provider, err := aws.NewProvider(ctx, aws.AuthConfig{
			Profile:              profile,
			RoleARN:              getProfileRoleARN(profile),
			WebIdentityTokenFile: webIdentityToken,
		})
		if err != nil {
			continue
		}

		accounts, err := provider.GetAccounts(ctx)
		if err != nil {
			continue
		}

		for _, account := range accounts {
			report, err := provider.RunAudit(ctx, account.ID, core.AuditOptions{
				Regions:       regions,
				CheckUntagged: true,
				CheckStopped:  true,
				CheckUnused:   true,
			})
			if err != nil {
				continue
			}

			spinner.Success("Audit complete")
			ui.PrintAuditReport(report, account.Name)
		}
	}

	return nil
}

// Helper functions

func parseTags(tagStrings []string) map[string]string {
	result := make(map[string]string)
	for _, t := range tagStrings {
		parts := splitFirst(t, "=")
		if len(parts) == 2 {
			result[parts[0]] = parts[1]
		}
	}
	return result
}

func splitFirst(s, sep string) []string {
	for i := 0; i < len(s); i++ {
		if s[i:i+len(sep)] == sep {
			return []string{s[:i], s[i+len(sep):]}
		}
	}
	return []string{s}
}

func getProfileRoleARN(profile string) string {
	// TODO: Support role ARN mapping from config
	if len(roleARNs) > 0 {
		return roleARNs[0]
	}
	return ""
}

func formatDateRange(results []core.AccountData) string {
	for _, r := range results {
		if r.Success {
			start := r.CostData.PreviousPeriodStart.Format("Jan 2")
			end := r.CostData.PreviousPeriodEnd.Format("Jan 2, 2006")
			return fmt.Sprintf("%s - %s", start, end)
		}
	}
	return "Previous Period"
}

// runAzureDashboard runs the dashboard for Azure.
func runAzureDashboard(ctx context.Context) error {
	if azureSubscriptionID == "" {
		return fmt.Errorf("--azure-subscription is required for Azure")
	}

	spinner, _ := ui.ShowSpinner("Fetching Azure cost data...")

	provider, err := azure.NewProvider(ctx, azure.AuthConfig{
		SubscriptionID: azureSubscriptionID,
		TenantID:       azureTenantID,
	})
	if err != nil {
		spinner.Fail("Failed to connect to Azure")
		return err
	}

	var results []core.AccountData
	accounts, err := provider.GetAccounts(ctx)
	if err != nil {
		return err
	}

	for _, account := range accounts {
		tagMap := parseTags(tags)
		costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
			Tags:      tagMap,
			TimeRange: core.TimeRange{Days: timeRange},
		})
		if err != nil {
			results = append(results, core.AccountData{
				Account: account,
				Success: false,
				Error:   err,
			})
			continue
		}

		computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)

		results = append(results, core.AccountData{
			Account:        account,
			CostData:       *costData,
			ComputeSummary: computeSummary,
			Success:        true,
		})
	}

	spinner.Success("Azure cost data fetched")
	ui.PrintCostTable(results, "Previous Period", "Current Period")
	return nil
}

// runGCPDashboard runs the dashboard for GCP.
func runGCPDashboard(ctx context.Context) error {
	spinner, _ := ui.ShowSpinner("Fetching GCP cost data...")

	provider, err := gcp.NewProvider(ctx, gcpProjectID, "")
	if err != nil {
		spinner.Fail("Failed to connect to GCP")
		return err
	}

	var results []core.AccountData
	accounts, err := provider.GetAccounts(ctx)
	if err != nil {
		return err
	}

	for _, account := range accounts {
		tagMap := parseTags(tags)
		costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
			Tags:      tagMap,
			TimeRange: core.TimeRange{Days: timeRange},
		})
		if err != nil {
			results = append(results, core.AccountData{
				Account: account,
				Success: false,
				Error:   err,
			})
			continue
		}

		computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)

		results = append(results, core.AccountData{
			Account:        account,
			CostData:       *costData,
			ComputeSummary: computeSummary,
			Success:        true,
		})
	}

	spinner.Success("GCP cost data fetched")
	ui.PrintCostTable(results, "Previous Period", "Current Period")
	return nil
}

// runMultiCloudDashboard runs the dashboard for all configured clouds.
func runMultiCloudDashboard(ctx context.Context) error {
	spinner, _ := ui.ShowSpinner("Fetching multi-cloud cost data...")

	var allResults []core.AccountData

	// Fetch AWS data
	awsProfiles, _ := resolveProfiles()
	for _, profile := range awsProfiles {
		provider, err := aws.NewProvider(ctx, aws.AuthConfig{
			Profile:              profile,
			RoleARN:              getProfileRoleARN(profile),
			WebIdentityTokenFile: webIdentityToken,
		})
		if err != nil {
			continue
		}

		accounts, err := provider.GetAccounts(ctx)
		if err != nil {
			continue
		}

		for _, account := range accounts {
			tagMap := parseTags(tags)
			costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
				Tags:      tagMap,
				TimeRange: core.TimeRange{Days: timeRange},
			})
			if err != nil {
				continue
			}

			computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)
			budgets, _ := provider.GetBudgets(ctx, account.ID)
			costData.Budgets = budgets

			allResults = append(allResults, core.AccountData{
				Account:        account,
				CostData:       *costData,
				ComputeSummary: computeSummary,
				Success:        true,
			})
		}
	}

	// Fetch Azure data if configured
	if azureSubscriptionID != "" {
		provider, err := azure.NewProvider(ctx, azure.AuthConfig{
			SubscriptionID: azureSubscriptionID,
			TenantID:       azureTenantID,
		})
		if err == nil {
			accounts, _ := provider.GetAccounts(ctx)
			for _, account := range accounts {
				tagMap := parseTags(tags)
				costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
					Tags:      tagMap,
					TimeRange: core.TimeRange{Days: timeRange},
				})
				if err == nil {
					computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)
					allResults = append(allResults, core.AccountData{
						Account:        account,
						CostData:       *costData,
						ComputeSummary: computeSummary,
						Success:        true,
					})
				}
			}
		}
	}

	// Fetch GCP data if configured
	if gcpProjectID != "" {
		provider, err := gcp.NewProvider(ctx, gcpProjectID, "")
		if err == nil {
			accounts, _ := provider.GetAccounts(ctx)
			for _, account := range accounts {
				tagMap := parseTags(tags)
				costData, err := provider.GetCostData(ctx, account.ID, core.CostFilter{
					Tags:      tagMap,
					TimeRange: core.TimeRange{Days: timeRange},
				})
				if err == nil {
					computeSummary, _ := provider.GetComputeSummary(ctx, account.ID, regions)
					allResults = append(allResults, core.AccountData{
						Account:        account,
						CostData:       *costData,
						ComputeSummary: computeSummary,
						Success:        true,
					})
				}
			}
		}
	}

	spinner.Success("Multi-cloud cost data fetched")

	// Calculate totals
	var totalCurrent, totalPrevious float64
	for _, r := range allResults {
		if r.Success {
			totalCurrent += r.CostData.CurrentPeriodCost
			totalPrevious += r.CostData.PreviousPeriodCost
		}
	}

	// Print results
	ui.PrintCostTable(allResults, "Previous Period", "Current Period")

	// Print multi-cloud summary
	if len(allResults) > 1 {
		mom := float64(0)
		if totalPrevious > 0 {
			mom = ((totalCurrent - totalPrevious) / totalPrevious) * 100
		}
		fmt.Printf("\n📊 Multi-Cloud Summary: $%.2f current, $%.2f previous (%.1f%% MoM)\n",
			totalCurrent, totalPrevious, mom)
	}

	return nil
}

// applyConfigFile loads --config-file and uses its values as defaults for root flags
// that were not set on the command line.
func applyConfigFile(cmd *cobra.Command, args []string) error {
	if configFile == "" {
		return nil
	}
	cfg, err := loadPlatformConfig()
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	set := func(name string) bool { f := cmd.Flags().Lookup(name); return f == nil || f.Changed }
	if !set("profiles") && len(cfg.Profiles) > 0 {
		profiles = cfg.Profiles
	}
	if !set("regions") && len(cfg.Regions) > 0 {
		regions = cfg.Regions
	}
	if !set("combine") {
		combine = cfg.Combine
	}
	if !set("time-range") && cfg.TimeRange != 0 {
		timeRange = cfg.TimeRange
	}
	if !set("tag") && len(cfg.Tags) > 0 {
		tags = cfg.Tags
	}
	if !set("trend") {
		trend = cfg.Trend
	}
	if !set("audit") {
		audit = cfg.Audit
	}
	if !set("report-name") && cfg.ReportName != "" {
		reportName = cfg.ReportName
	}
	if !set("report-type") && len(cfg.ReportType) > 0 {
		reportType = cfg.ReportType
	}
	if !set("dir") && cfg.Dir != "" {
		outputDir = cfg.Dir
	}
	if !set("s3-bucket") && cfg.S3Bucket != "" {
		s3Bucket = cfg.S3Bucket
	}
	if !set("s3-prefix") && cfg.S3Prefix != "" {
		s3Prefix = cfg.S3Prefix
	}
	if !set("s3-profile") && cfg.S3Profile != "" {
		s3Profile = cfg.S3Profile
	}
	if !set("slack") && cfg.SlackChannel != "" {
		slackChannel = cfg.SlackChannel
	}
	if !set("cloud") && cfg.Cloud != "" {
		cloud = cfg.Cloud
	}
	if !set("role-arns") && len(cfg.RoleARNs) > 0 {
		roleARNs = cfg.RoleARNs
	}
	if !set("web-identity-token-file") && cfg.WebIdentityTokenFile != "" {
		webIdentityToken = cfg.WebIdentityTokenFile
	}
	if !set("azure-subscription") && cfg.AzureSubscriptionID != "" {
		azureSubscriptionID = cfg.AzureSubscriptionID
	}
	if !set("azure-tenant") && cfg.AzureTenantID != "" {
		azureTenantID = cfg.AzureTenantID
	}
	if !set("gcp-project") && cfg.GCPProjectID != "" {
		gcpProjectID = cfg.GCPProjectID
	}
	return nil
}
