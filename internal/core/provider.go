// Package core contains cloud-agnostic types and interfaces for the FinOps dashboard.
package core

import (
	"context"
	"time"
)

// CloudProvider is the interface that all cloud providers must implement.
// This enables a unified API for AWS, Azure, and GCP.
type CloudProvider interface {
	// Cloud returns the cloud provider type.
	Cloud() Cloud

	// GetAccounts returns all accessible accounts for this provider.
	// For AWS: accounts accessible via profiles or AssumeRole
	// For Azure: subscriptions
	// For GCP: projects
	GetAccounts(ctx context.Context) ([]Account, error)

	// GetCostData retrieves cost data for an account with optional filters.
	GetCostData(ctx context.Context, accountID string, filter CostFilter) (*CostData, error)

	// GetTrend retrieves cost trend data for the specified number of months.
	GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]TrendPoint, error)

	// GetComputeInstances retrieves all compute instances in the specified regions.
	GetComputeInstances(ctx context.Context, accountID string, regions []string) ([]ComputeInstance, error)

	// GetComputeSummary retrieves a summary of compute instance states.
	GetComputeSummary(ctx context.Context, accountID string, regions []string) (*ComputeInstanceSummary, error)

	// GetBudgets retrieves all budgets for an account.
	GetBudgets(ctx context.Context, accountID string) ([]Budget, error)

	// RunAudit performs a FinOps audit and returns the report.
	RunAudit(ctx context.Context, accountID string, opts AuditOptions) (*AuditReport, error)
}

// ProviderConfig is the base configuration for any cloud provider.
type ProviderConfig struct {
	// Common fields
	Regions []string // Regions to operate in

	// AWS-specific
	AWSProfile              string // AWS CLI profile name
	AWSRoleARN              string // Role ARN for AssumeRole
	AWSWebIdentityTokenFile string // Token file for web identity
	AWSExternalID           string // External ID for AssumeRole

	// Azure-specific
	AzureSubscriptionID string // Azure subscription ID
	AzureTenantID       string // Azure tenant ID
	AzureClientID       string // Azure client/app ID
	AzureClientSecret   string // Azure client secret

	// GCP-specific
	GCPProjectID            string // GCP project ID
	GCPCredentialsFile      string // Path to service account JSON
	GCPBillingExportDataset string // BigQuery dataset for billing export
}

// ProviderFactory creates cloud providers based on configuration.
type ProviderFactory interface {
	// CreateProvider creates a provider for the specified cloud.
	CreateProvider(ctx context.Context, cloud Cloud, config ProviderConfig) (CloudProvider, error)
}

// CostCollector collects daily cost rows for the store.
type CostCollector interface {
	CollectDaily(ctx context.Context, accountID string, from, to time.Time) ([]CostRow, error)
}

// AnomalyLister lists provider-native cost anomalies.
type AnomalyLister interface {
	GetAnomalies(ctx context.Context, accountID string, from, to time.Time) ([]Anomaly, error)
}

// SpendBudgeter is implemented by providers whose budgets carry no spend of their own. The
// collector passes the month-to-date spend it has stored instead of paying to query it again.
type SpendBudgeter interface {
	BudgetsForSpend(ctx context.Context, accountID string, spend float64, currency string) ([]Budget, error)
}

// TagGatedCollector is implemented by providers whose tag-breakdown passes are billed or rate limited
// per request and can therefore be skipped on most runs. withTags=false collects only the untagged cost rows.
type TagGatedCollector interface {
	CollectDailyTags(ctx context.Context, accountID string, from, to time.Time, withTags bool) ([]CostRow, error)
}
