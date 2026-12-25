// Package gcp implements the CloudProvider interface for Google Cloud Platform.
package gcp

import (
	"context"
	"fmt"

	"cloud.google.com/go/compute/metadata"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Provider implements core.CloudProvider for GCP.
type Provider struct {
	projectID    string
	jobProject   string
	opts         []option.ClientOption
	billingTable string
	export       *Export
}

// NewProvider creates a new GCP provider.
func NewProvider(ctx context.Context, projectID, credentialsFile string) (*Provider, error) {
	var opts []option.ClientOption
	if credentialsFile != "" {
		// The operator chooses this file, and it may hold any credential type.
		opts = append(opts, option.WithCredentialsFile(credentialsFile)) //nolint:staticcheck
	}
	return NewProviderWithOptions(projectID, opts, ""), nil
}

// NewProviderWithOptions creates a GCP provider from prepared client options.
// billingTable is the BigQuery billing export table (project.dataset.table).
func NewProviderWithOptions(projectID string, opts []option.ClientOption, billingTable string) *Provider {
	return &Provider{projectID: projectID, jobProject: projectID, opts: opts, billingTable: billingTable,
		export: &Export{projects: []string{projectID}}}
}

// SetJobProject lets a central collector pay for queries on a shared export.
func (p *Provider) SetJobProject(id string) {
	if id != "" {
		p.jobProject = id
	}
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
			projectID, err = metadata.ProjectIDWithContext(ctx)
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
	return p.opts
}

// Options returns the client options this provider was built with.
func (p *Provider) Options() []option.ClientOption { return p.opts }
