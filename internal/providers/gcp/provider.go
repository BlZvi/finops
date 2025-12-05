// Package gcp implements the CloudProvider interface for Google Cloud Platform.
package gcp

import (
	"context"
	"fmt"

	billing "cloud.google.com/go/billing/apiv1"
	"cloud.google.com/go/billing/apiv1/billingpb"
	"cloud.google.com/go/compute/metadata"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Provider implements core.CloudProvider for GCP.
type Provider struct {
	projectID       string
	credentialsFile string
}

// NewProvider creates a new GCP provider.
func NewProvider(ctx context.Context, projectID, credentialsFile string) (*Provider, error) {
	return &Provider{
		projectID:       projectID,
		credentialsFile: credentialsFile,
	}, nil
}

// Cloud returns the cloud provider type.
func (p *Provider) Cloud() core.Cloud {
	return core.CloudGCP
}

// GetAccounts returns accessible GCP projects (mapped to core.Account).
// Note: In GCP, a "Billing Account" pays for "Projects".
// This function returns the Project ID as the account identifier.
func (p *Provider) GetAccounts(ctx context.Context) ([]core.Account, error) {
	projectID := p.projectID

	// Auto-detect project ID if not configured and running on GCP
	if projectID == "" {
		if metadata.OnGCE() {
			var err error
			projectID, err = metadata.ProjectID()
			if err != nil {
				return nil, fmt.Errorf("failed to detect GCP project ID from metadata: %w", err)
			}
		}
	}

	if projectID != "" {
		return []core.Account{
			{
				ID:    projectID,
				Name:  projectID,
				Cloud: core.CloudGCP,
			},
		}, nil
	}

	return nil, fmt.Errorf("gcp_project_id is required (or run on GCP for auto-detection)")
}

// clientOptions returns options for creating GCP clients.
func (p *Provider) clientOptions() []option.ClientOption {
	var opts []option.ClientOption
	if p.credentialsFile != "" {
		opts = append(opts, option.WithCredentialsFile(p.credentialsFile))
	}
	return opts
}

// GetCostData retrieves cost data for a GCP project.
// Note: Without BigQuery export, granular cost data is limited.
// This implementation fetches the billing account info associated with the project.
func (p *Provider) GetCostData(ctx context.Context, accountID string, filter core.CostFilter) (*core.CostData, error) {
	c, err := billing.NewCloudBillingClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, fmt.Errorf("failed to create billing client: %w", err)
	}
	defer c.Close()

	// 1. Get Project Billing Info to find the Billing Account
	info, err := c.GetProjectBillingInfo(ctx, &billingpb.GetProjectBillingInfoRequest{
		Name: fmt.Sprintf("projects/%s", accountID),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get project billing info: %w", err)
	}

	if !info.BillingEnabled {
		return &core.CostData{
			AccountID: accountID,
			Currency:  "USD",
		}, nil
	}

	// 2. Get Billing Account details
	// Note: The standard Billing API doesn't provide "current month spend" directly
	// like AWS Cost Explorer. That requires BigQuery.
	// For now, we'll return a placeholder or require BigQuery config.

	return &core.CostData{
		AccountID:    accountID,
		Currency:     "USD",
		ServiceCosts: []core.ServiceCost{},
		// Note: Real cost data requires BigQuery implementation
	}, nil
}

// GetTrend retrieves cost trend data.
func (p *Provider) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]core.TrendPoint, error) {
	// Placeholder: Requires BigQuery export
	return []core.TrendPoint{}, nil
}

// GetBudgets retrieves budgets for a GCP billing account.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	// Budgets API requires Billing Account ID, not Project ID.
	// We first need to look up the billing account.
	c, err := billing.NewCloudBillingClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer c.Close()

	info, err := c.GetProjectBillingInfo(ctx, &billingpb.GetProjectBillingInfoRequest{
		Name: fmt.Sprintf("projects/%s", accountID),
	})
	if err != nil {
		return nil, err
	}

	if !info.BillingEnabled {
		return []core.Budget{}, nil
	}

	// Use Budget API client (separate from CloudBillingClient)
	// budgetClient, err := budgets.NewBudgetClient(ctx, p.clientOptions()...)
	// ... implementation requires cloud.google.com/go/billing/budgets/apiv1
	// For now, returning empty list to avoid adding another dependency if not strictly needed yet.
	return []core.Budget{}, nil
}
