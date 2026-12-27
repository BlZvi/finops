// Package temporal provides Temporal workflow activities for FinOps operations.
// These activities can be imported and registered with a Temporal worker.
package temporal

import (
	"context"
	"fmt"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
	"github.com/BlZvi/finops-dashboard/internal/providers/azure"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

// CloudConfig contains configuration for a cloud provider.
type CloudConfig struct {
	Cloud string `json:"cloud"` // aws, azure, gcp

	// AWS
	AWSProfile              string `json:"aws_profile,omitempty"`
	AWSRegion               string `json:"aws_region,omitempty"`
	AWSRoleARN              string `json:"aws_role_arn,omitempty"`
	AWSWebIdentityToken     string `json:"aws_web_identity_token,omitempty"`
	AWSWebIdentityTokenFile string `json:"aws_web_identity_token_file,omitempty"`
	AWSAccessKeyID          string `json:"aws_access_key_id,omitempty"`
	AWSSecretAccessKey      string `json:"aws_secret_access_key,omitempty"`
	AWSSessionToken         string `json:"aws_session_token,omitempty"`

	// Azure
	AzureSubscriptionID string `json:"azure_subscription_id,omitempty"`
	AzureTenantID       string `json:"azure_tenant_id,omitempty"`
	AzureClientID       string `json:"azure_client_id,omitempty"`
	AzureClientSecret   string `json:"azure_client_secret,omitempty"`

	// GCP
	GCPProjectID       string `json:"gcp_project_id,omitempty"`
	GCPCredentialsFile string `json:"gcp_credentials_file,omitempty"`
}

// CostDataInput is the input for GetCostData activity.
type CostDataInput struct {
	Config        CloudConfig       `json:"config"`
	AccountID     string            `json:"account_id"`
	TimeRangeDays int               `json:"time_range_days"`
	Tags          map[string]string `json:"tags,omitempty"`
}

// CostDataOutput is the output for GetCostData activity.
type CostDataOutput struct {
	AccountID          string             `json:"account_id"`
	Cloud              string             `json:"cloud"`
	CurrentPeriodCost  float64            `json:"current_period_cost"`
	PreviousPeriodCost float64            `json:"previous_period_cost"`
	PercentChange      float64            `json:"percent_change"`
	Currency           string             `json:"currency"`
	ServiceCosts       []core.ServiceCost `json:"service_costs"`
	Trend              []core.TrendPoint  `json:"trend,omitempty"`
	FetchedAt          time.Time          `json:"fetched_at"`
}

// AuditInput is the input for RunAudit activity.
type AuditInput struct {
	Config        CloudConfig `json:"config"`
	AccountID     string      `json:"account_id"`
	Regions       []string    `json:"regions,omitempty"`
	CheckUntagged bool        `json:"check_untagged"`
	CheckStopped  bool        `json:"check_stopped"`
	CheckUnused   bool        `json:"check_unused"`
}

// AuditOutput is the output for RunAudit activity.
type AuditOutput struct {
	AccountID         string                  `json:"account_id"`
	Cloud             string                  `json:"cloud"`
	StoppedInstances  []core.ComputeInstance  `json:"stopped_instances,omitempty"`
	UntaggedResources []core.UntaggedResource `json:"untagged_resources,omitempty"`
	UnusedVolumes     []core.UnusedResource   `json:"unused_volumes,omitempty"`
	GP2Volumes        []core.GP2Volume        `json:"gp2_volumes,omitempty"`
	Errors            []core.AuditError       `json:"errors,omitempty"`
	UnusedIPs         []core.UnusedResource   `json:"unused_ips,omitempty"`
	FetchedAt         time.Time               `json:"fetched_at"`
}

// Activities contains all Temporal activities for FinOps.
type Activities struct{}

// NewActivities creates a new Activities instance.
func NewActivities() *Activities {
	return &Activities{}
}

// GetCostData fetches cost data from a cloud provider.
// Activity name: "GetCostData"
func (a *Activities) GetCostData(ctx context.Context, input CostDataInput) (*CostDataOutput, error) {
	provider, err := createProvider(ctx, input.Config)
	if err != nil {
		return nil, fmt.Errorf("failed to create provider: %w", err)
	}

	costData, err := provider.GetCostData(ctx, input.AccountID, core.CostFilter{
		Tags:      input.Tags,
		TimeRange: core.TimeRange{Days: input.TimeRangeDays},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get cost data: %w", err)
	}

	// Calculate percent change
	var percentChange float64
	if costData.PreviousPeriodCost > 0 {
		percentChange = ((costData.CurrentPeriodCost - costData.PreviousPeriodCost) / costData.PreviousPeriodCost) * 100
	}

	// Get trend data (6 months)
	trend, _ := provider.GetTrend(ctx, input.AccountID, 6, input.Tags)

	return &CostDataOutput{
		AccountID:          input.AccountID,
		Cloud:              input.Config.Cloud,
		CurrentPeriodCost:  costData.CurrentPeriodCost,
		PreviousPeriodCost: costData.PreviousPeriodCost,
		PercentChange:      percentChange,
		Currency:           costData.Currency,
		ServiceCosts:       costData.ServiceCosts,
		Trend:              trend,
		FetchedAt:          time.Now(),
	}, nil
}

// RunAudit runs a FinOps audit on a cloud provider.
// Activity name: "RunAudit"
func (a *Activities) RunAudit(ctx context.Context, input AuditInput) (*AuditOutput, error) {
	provider, err := createProvider(ctx, input.Config)
	if err != nil {
		return nil, fmt.Errorf("failed to create provider: %w", err)
	}

	report, err := provider.RunAudit(ctx, input.AccountID, core.AuditOptions{
		Regions:       input.Regions,
		CheckUntagged: input.CheckUntagged,
		CheckStopped:  input.CheckStopped,
		CheckUnused:   input.CheckUnused,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to run audit: %w", err)
	}

	return &AuditOutput{
		AccountID:         input.AccountID,
		Cloud:             input.Config.Cloud,
		StoppedInstances:  report.StoppedInstances,
		UntaggedResources: report.UntaggedResources,
		UnusedVolumes:     report.UnusedVolumes,
		GP2Volumes:        report.GP2Volumes,
		Errors:            report.Errors,
		UnusedIPs:         report.UnusedIPs,
		FetchedAt:         time.Now(),
	}, nil
}

// GetAccounts lists accounts for a cloud provider.
// Activity name: "GetAccounts"
func (a *Activities) GetAccounts(ctx context.Context, config CloudConfig) ([]core.Account, error) {
	provider, err := createProvider(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create provider: %w", err)
	}

	return provider.GetAccounts(ctx)
}

// GetComputeSummary gets compute instance summary.
// Activity name: "GetComputeSummary"
func (a *Activities) GetComputeSummary(ctx context.Context, config CloudConfig, accountID string, regions []string) (*core.ComputeInstanceSummary, error) {
	provider, err := createProvider(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create provider: %w", err)
	}

	return provider.GetComputeSummary(ctx, accountID, regions)
}

// createProvider creates a cloud provider based on configuration.
func createProvider(ctx context.Context, cfg CloudConfig) (core.CloudProvider, error) {
	switch cfg.Cloud {
	case "aws":
		return aws.NewProvider(ctx, aws.AuthConfig{
			Profile:              cfg.AWSProfile,
			Region:               cfg.AWSRegion,
			RoleARN:              cfg.AWSRoleARN,
			WebIdentityTokenFile: cfg.AWSWebIdentityTokenFile,
			WebIdentityToken:     cfg.AWSWebIdentityToken,
			AccessKeyID:          cfg.AWSAccessKeyID,
			SecretAccessKey:      cfg.AWSSecretAccessKey,
			SessionToken:         cfg.AWSSessionToken,
		})

	case "azure":
		return azure.NewProvider(ctx, azure.AuthConfig{
			SubscriptionID: cfg.AzureSubscriptionID,
			TenantID:       cfg.AzureTenantID,
			ClientID:       cfg.AzureClientID,
			ClientSecret:   cfg.AzureClientSecret,
		})

	case "gcp":
		return gcp.NewProvider(ctx, cfg.GCPProjectID, cfg.GCPCredentialsFile)

	default:
		return nil, fmt.Errorf("unsupported cloud provider: %s", cfg.Cloud)
	}
}
