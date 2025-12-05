// Package aws implements the CloudProvider interface for AWS.
package aws

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Provider implements core.CloudProvider for AWS.
type Provider struct {
	cfg     aws.Config
	profile string
}

// NewProvider creates a new AWS provider with the specified authentication.
func NewProvider(ctx context.Context, auth AuthConfig) (*Provider, error) {
	cfg, err := NewSession(ctx, auth)
	if err != nil {
		return nil, err
	}

	return &Provider{
		cfg:     cfg,
		profile: auth.Profile,
	}, nil
}

// NewProviderWithConfig creates a new AWS provider with an existing config.
func NewProviderWithConfig(cfg aws.Config, profile string) *Provider {
	return &Provider{
		cfg:     cfg,
		profile: profile,
	}
}

// Cloud returns the cloud provider type.
func (p *Provider) Cloud() core.Cloud {
	return core.CloudAWS
}

// GetAccounts returns the AWS account(s) accessible with current credentials.
func (p *Provider) GetAccounts(ctx context.Context) ([]core.Account, error) {
	stsClient := sts.NewFromConfig(p.cfg)
	identity, err := stsClient.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, err
	}

	displayName := p.profile
	if displayName == "" {
		displayName = "default"
	}

	return []core.Account{
		{
			ID:    aws.ToString(identity.Account),
			Name:  displayName,
			Cloud: core.CloudAWS,
			Metadata: map[string]string{
				"arn":     aws.ToString(identity.Arn),
				"user_id": aws.ToString(identity.UserId),
			},
		},
	}, nil
}

// Config returns the underlying AWS config (for use by other internal packages).
func (p *Provider) Config() aws.Config {
	return p.cfg
}

// ConfigForRegion returns a copy of the AWS config for a specific region.
func (p *Provider) ConfigForRegion(region string) aws.Config {
	cfg := p.cfg.Copy()
	cfg.Region = region
	return cfg
}

// Profile returns the AWS profile name.
func (p *Provider) Profile() string {
	return p.profile
}
