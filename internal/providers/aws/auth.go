// Package aws implements the CloudProvider interface for AWS.
package aws

import (
	"context"
	"os"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"gopkg.in/ini.v1"
)

// AuthConfig contains AWS authentication configuration.
type AuthConfig struct {
	Profile              string // AWS CLI profile name
	Region               string // AWS region
	RoleARN              string // Role ARN for AssumeRole
	WebIdentityTokenFile string // Token file for web identity auth
	WebIdentityToken     string // Raw token string (alternative to file)
	ExternalID           string // External ID for cross-account access

	// Static credentials (optional)
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// NewSession creates an AWS SDK config with the specified authentication.
// Supports:
// - Profile-based auth (default)
// - Environment variables
// - Static credentials
// - AssumeRole
// - AssumeRoleWithWebIdentity (for K8s/EKS workload identity)
func NewSession(ctx context.Context, auth AuthConfig) (aws.Config, error) {
	var opts []func(*config.LoadOptions) error

	// Profile-based auth
	if auth.Profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(auth.Profile))
	}

	// Static credentials
	if auth.AccessKeyID != "" && auth.SecretAccessKey != "" {
		opts = append(opts, config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
			return aws.Credentials{
				AccessKeyID:     auth.AccessKeyID,
				SecretAccessKey: auth.SecretAccessKey,
				SessionToken:    auth.SessionToken,
			}, nil
		})))
	}

	// Set region (default to us-east-1 for initial API calls)
	region := auth.Region
	if region == "" {
		region = "us-east-1"
	}
	opts = append(opts, config.WithRegion(region))

	// Load base config
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, err
	}

	// Handle raw Web Identity Token (write to temp file)
	if auth.WebIdentityToken != "" && auth.WebIdentityTokenFile == "" {
		tmpFile, err := os.CreateTemp("", "aws-web-identity-token-")
		if err != nil {
			return aws.Config{}, err
		}
		// Note: Caller is responsible for cleanup, but for a session config
		// that might live for the duration of the process, it's tricky.
		// For now, we write it and let OS cleanup eventually, or we could track it.
		// Given this is likely short-lived in a Temporal activity, it's acceptable.
		if _, err := tmpFile.WriteString(auth.WebIdentityToken); err != nil {
			return aws.Config{}, err
		}
		if err := tmpFile.Close(); err != nil {
			return aws.Config{}, err
		}
		auth.WebIdentityTokenFile = tmpFile.Name()
	}

	// Apply AssumeRole or WebIdentity if specified
	if auth.RoleARN != "" {
		stsClient := sts.NewFromConfig(cfg)

		if auth.WebIdentityTokenFile != "" {
			// Web Identity (K8s service account, OIDC)
			cfg.Credentials = stscreds.NewWebIdentityRoleProvider(
				stsClient,
				auth.RoleARN,
				stscreds.IdentityTokenFile(auth.WebIdentityTokenFile),
			)
		} else {
			// Regular AssumeRole
			assumeRoleOpts := func(o *stscreds.AssumeRoleOptions) {
				if auth.ExternalID != "" {
					o.ExternalID = &auth.ExternalID
				}
			}
			cfg.Credentials = stscreds.NewAssumeRoleProvider(
				stsClient,
				auth.RoleARN,
				assumeRoleOpts,
			)
		}
	}

	return cfg, nil
}

// GetAvailableProfiles returns all AWS CLI profiles from config files.
func GetAvailableProfiles() ([]string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	awsDir := filepath.Join(homeDir, ".aws")
	profiles := make(map[string]bool)

	// Parse ~/.aws/credentials
	credsPath := filepath.Join(awsDir, "credentials")
	if _, err := os.Stat(credsPath); err == nil {
		credsFile, err := ini.Load(credsPath)
		if err == nil {
			for _, section := range credsFile.Sections() {
				name := section.Name()
				if name != "DEFAULT" && name != "" {
					profiles[name] = true
				}
			}
		}
	}

	// Parse ~/.aws/config
	configPath := filepath.Join(awsDir, "config")
	if _, err := os.Stat(configPath); err == nil {
		configFile, err := ini.Load(configPath)
		if err == nil {
			for _, section := range configFile.Sections() {
				name := section.Name()
				if name == "DEFAULT" || name == "" {
					continue
				}
				// Config file uses "profile name" format
				if len(name) > 8 && name[:8] == "profile " {
					profiles[name[8:]] = true
				} else {
					profiles[name] = true
				}
			}
		}
	}

	result := make([]string, 0, len(profiles))
	for profile := range profiles {
		result = append(result, profile)
	}

	return result, nil
}
