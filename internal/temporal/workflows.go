// Package temporal provides example Temporal workflows for FinOps operations.
package temporal

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// FinOpsReportInput is the input for the FinOpsReport workflow.
type FinOpsReportInput struct {
	// Clouds to include: aws, azure, gcp, or all
	Clouds []string `json:"clouds"`

	// AWS configuration
	AWSProfiles []string `json:"aws_profiles,omitempty"`
	AWSRegions  []string `json:"aws_regions,omitempty"`
	AWSRoleARN  string   `json:"aws_role_arn,omitempty"`

	// Azure configuration
	AzureSubscriptionID string `json:"azure_subscription_id,omitempty"`
	AzureTenantID       string `json:"azure_tenant_id,omitempty"`
	AzureClientID       string `json:"azure_client_id,omitempty"`
	AzureClientSecret   string `json:"azure_client_secret,omitempty"`

	// GCP configuration
	GCPProjectID       string `json:"gcp_project_id,omitempty"`
	GCPCredentialsFile string `json:"gcp_credentials_file,omitempty"`

	// Report options
	TimeRangeDays int               `json:"time_range_days"`
	Tags          map[string]string `json:"tags,omitempty"`
	IncludeAudit  bool              `json:"include_audit"`
}

// FinOpsReportOutput is the output of the FinOpsReport workflow.
type FinOpsReportOutput struct {
	Results           []CostDataOutput `json:"results"`
	TotalCurrentCost  float64          `json:"total_current_cost"`
	TotalPreviousCost float64          `json:"total_previous_cost"`
	OverallMoM        float64          `json:"overall_mom"`
	GeneratedAt       time.Time        `json:"generated_at"`
}

// FinOpsReportWorkflow fetches cost data from multiple cloud providers.
// This workflow demonstrates how to use the FinOps activities in a Temporal workflow.
//
// Usage:
//  1. Register this workflow with your Temporal worker
//  2. Start the workflow with FinOpsReportInput
//  3. The workflow will fetch data from all configured clouds in parallel
//  4. Results are aggregated with MoM calculations
//
// Example worker setup:
//
//	w := worker.New(c, "finops-task-queue", worker.Options{})
//	w.RegisterWorkflow(temporal.FinOpsReportWorkflow)
//	w.RegisterActivity(temporal.NewActivities())
func FinOpsReportWorkflow(ctx workflow.Context, input FinOpsReportInput) (*FinOpsReportOutput, error) {
	// Activity options
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	activities := &Activities{}
	var results []CostDataOutput

	// Determine which clouds to query
	clouds := input.Clouds
	if len(clouds) == 0 {
		clouds = []string{"aws"} // default to AWS
	}

	// Check if "all" is specified
	includeAll := false
	for _, c := range clouds {
		if c == "all" {
			includeAll = true
			break
		}
	}
	if includeAll {
		clouds = []string{"aws", "azure", "gcp"}
	}

	// Launch activities for each cloud in parallel
	var futures []workflow.Future

	for _, cloudName := range clouds {
		switch cloudName {
		case "aws":
			if len(input.AWSProfiles) > 0 {
				for _, profile := range input.AWSProfiles {
					cfg := CloudConfig{
						Cloud:      "aws",
						AWSProfile: profile,
						AWSRoleARN: input.AWSRoleARN,
					}
					future := workflow.ExecuteActivity(ctx, activities.GetAccounts, cfg)
					futures = append(futures, future)
				}
			}

		case "azure":
			if input.AzureSubscriptionID != "" {
				cfg := CloudConfig{
					Cloud:               "azure",
					AzureSubscriptionID: input.AzureSubscriptionID,
					AzureTenantID:       input.AzureTenantID,
					AzureClientID:       input.AzureClientID,
					AzureClientSecret:   input.AzureClientSecret,
				}
				costInput := CostDataInput{
					Config:        cfg,
					AccountID:     input.AzureSubscriptionID,
					TimeRangeDays: input.TimeRangeDays,
					Tags:          input.Tags,
				}
				future := workflow.ExecuteActivity(ctx, activities.GetCostData, costInput)
				futures = append(futures, future)
			}

		case "gcp":
			if input.GCPProjectID != "" {
				cfg := CloudConfig{
					Cloud:              "gcp",
					GCPProjectID:       input.GCPProjectID,
					GCPCredentialsFile: input.GCPCredentialsFile,
				}
				costInput := CostDataInput{
					Config:        cfg,
					AccountID:     input.GCPProjectID,
					TimeRangeDays: input.TimeRangeDays,
					Tags:          input.Tags,
				}
				future := workflow.ExecuteActivity(ctx, activities.GetCostData, costInput)
				futures = append(futures, future)
			}
		}
	}

	// Collect results
	for _, future := range futures {
		var output CostDataOutput
		if err := future.Get(ctx, &output); err != nil {
			// Log error but continue with other results
			workflow.GetLogger(ctx).Error("Failed to get cost data", "error", err)
			continue
		}
		results = append(results, output)
	}

	// Calculate totals
	output := &FinOpsReportOutput{
		Results:     results,
		GeneratedAt: workflow.Now(ctx),
	}

	for _, r := range results {
		output.TotalCurrentCost += r.CurrentPeriodCost
		output.TotalPreviousCost += r.PreviousPeriodCost
	}

	if output.TotalPreviousCost > 0 {
		output.OverallMoM = ((output.TotalCurrentCost - output.TotalPreviousCost) / output.TotalPreviousCost) * 100
	}

	return output, nil
}

// ScheduledAuditWorkflow runs periodic FinOps audits.
// Schedule this workflow to run daily or weekly using Temporal Schedules.
//
// Example schedule creation:
//
//	client.ScheduleClient().Create(ctx, client.ScheduleOptions{
//	    ID: "daily-finops-audit",
//	    Spec: client.ScheduleSpec{
//	        CronExpressions: []string{"0 9 * * *"}, // Daily at 9 AM
//	    },
//	    Action: &client.ScheduleWorkflowAction{
//	        Workflow: temporal.ScheduledAuditWorkflow,
//	        Args:     []interface{}{input},
//	    },
//	})
func ScheduledAuditWorkflow(ctx workflow.Context, input FinOpsReportInput) (*AuditOutput, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Minute,
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	activities := &Activities{}

	// Run audit for each configured cloud
	for _, cloudName := range input.Clouds {
		var cfg CloudConfig

		switch cloudName {
		case "aws":
			if len(input.AWSProfiles) > 0 {
				cfg = CloudConfig{
					Cloud:      "aws",
					AWSProfile: input.AWSProfiles[0],
				}
			}
		case "azure":
			if input.AzureSubscriptionID != "" {
				cfg = CloudConfig{
					Cloud:               "azure",
					AzureSubscriptionID: input.AzureSubscriptionID,
					AzureTenantID:       input.AzureTenantID,
				}
			}
		case "gcp":
			if input.GCPProjectID != "" {
				cfg = CloudConfig{
					Cloud:        "gcp",
					GCPProjectID: input.GCPProjectID,
				}
			}
		}

		if cfg.Cloud != "" {
			auditInput := AuditInput{
				Config:        cfg,
				AccountID:     cfg.AzureSubscriptionID,
				CheckUntagged: true,
				CheckStopped:  true,
				CheckUnused:   true,
			}

			var output AuditOutput
			err := workflow.ExecuteActivity(ctx, activities.RunAudit, auditInput).Get(ctx, &output)
			if err != nil {
				workflow.GetLogger(ctx).Error("Audit failed", "cloud", cloudName, "error", err)
			}
		}
	}

	return nil, nil
}
