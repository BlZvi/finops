package connect

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	orgtypes "github.com/aws/aws-sdk-go-v2/service/organizations/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/BlZvi/finops-dashboard/internal/core"
	awsprov "github.com/BlZvi/finops-dashboard/internal/providers/aws"
)

func awsRegion(s Spec) string {
	if r := s.param("region"); r != "" {
		return r
	}
	if len(s.Regions) > 0 {
		return s.Regions[0]
	}
	return "us-east-1"
}

func loadAWS(ctx context.Context, s Spec, extra ...func(*config.LoadOptions) error) (aws.Config, error) {
	opts := []func(*config.LoadOptions) error{
		config.WithRegion(awsRegion(s)),
		config.WithRetryer(func() aws.Retryer { return retry.AddWithMaxAttempts(retry.NewStandard(), 10) }),
	}
	return config.LoadDefaultConfig(ctx, append(opts, extra...)...)
}

func assumeRole(cfg aws.Config, s Spec, arn string) aws.Config {
	name := s.param("session_name")
	if name == "" {
		name = "finops"
	}
	prov := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), arn, func(o *stscreds.AssumeRoleOptions) {
		o.RoleSessionName = name
		if v := s.param("external_id"); v != "" {
			o.ExternalID = aws.String(v)
		}
		if v := s.param("duration_seconds"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				o.Duration = time.Duration(n) * time.Second
			}
		}
		if v := s.param("mfa_serial"); v != "" {
			o.SerialNumber = aws.String(v)
			o.TokenProvider = stscreds.StdinTokenProvider
		}
	})
	out := cfg.Copy()
	out.Credentials = aws.NewCredentialsCache(prov)
	return out
}

// baseAWSConfig builds credentials for methods other than organization.
func baseAWSConfig(ctx context.Context, s Spec, resolve Resolver, depth int) (aws.Config, error) {
	// assume_role and role_chain start from `source` or the default chain.
	startCfg := func() (aws.Config, error) {
		if src := s.param("source"); src != "" {
			if resolve == nil || depth > 4 {
				return aws.Config{}, fmt.Errorf("connection %s: cannot resolve source %s", s.Name, src)
			}
			ss, err := resolve(ctx, src)
			if err != nil {
				return aws.Config{}, err
			}
			return baseAWSConfig(ctx, ss, resolve, depth+1)
		}
		return loadAWS(ctx, s)
	}
	switch s.Method {
	case "default_chain":
		return loadAWS(ctx, s)
	case "profile":
		if err := s.require("profile"); err != nil {
			return aws.Config{}, err
		}
		return loadAWS(ctx, s, config.WithSharedConfigProfile(s.param("profile")))
	case "static_keys":
		if err := s.requireSecret("access_key_id", "secret_access_key"); err != nil {
			return aws.Config{}, err
		}
		return loadAWS(ctx, s, config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: s.Secret["access_key_id"], SecretAccessKey: s.Secret["secret_access_key"],
				SessionToken: s.Secret["session_token"]}, nil
		})))
	case "assume_role":
		if err := s.require("role_arn"); err != nil {
			return aws.Config{}, err
		}
		cfg, err := startCfg()
		if err != nil {
			return cfg, err
		}
		return assumeRole(cfg, s, s.param("role_arn")), nil
	case "role_chain":
		if err := s.require("role_arns"); err != nil {
			return aws.Config{}, err
		}
		cfg, err := startCfg()
		if err != nil {
			return cfg, err
		}
		for _, arn := range strings.Split(s.param("role_arns"), ",") {
			if arn = strings.TrimSpace(arn); arn != "" {
				cfg = assumeRole(cfg, s, arn)
			}
		}
		return cfg, nil
	case "gcp_federation":
		// Assume an AWS role with a Google ID token minted by the VM/pod service account
		// (metadata server, or impersonation of `service_account` if set).
		if err := s.require("role_arn"); err != nil {
			return aws.Config{}, err
		}
		cfg, err := loadAWS(ctx, s)
		if err != nil {
			return cfg, err
		}
		aud := s.param("audience")
		if aud == "" {
			aud = "sts.amazonaws.com"
		}
		ts, err := googleIDTokenSource(ctx, aud, s.param("service_account"))
		if err != nil {
			return aws.Config{}, fmt.Errorf("connection %s: %w", s.Name, err)
		}
		prov := stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(cfg), s.param("role_arn"), idTokenRetriever{ts})
		cfg.Credentials = aws.NewCredentialsCache(prov)
		return cfg, nil
	case "web_identity":
		if err := s.require("role_arn", "token_file"); err != nil {
			return aws.Config{}, err
		}
		cfg, err := loadAWS(ctx, s)
		if err != nil {
			return cfg, err
		}
		prov := stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(cfg), s.param("role_arn"), stscreds.IdentityTokenFile(s.param("token_file")))
		cfg.Credentials = aws.NewCredentialsCache(prov)
		return cfg, nil
	}
	return aws.Config{}, fmt.Errorf("connection %s: unknown aws method %s", s.Name, s.Method)
}

func buildAWS(ctx context.Context, s Spec, resolve Resolver) (*Result, error) {
	res := &Result{Providers: map[string]core.CloudProvider{}}
	if s.Method != "organization" {
		cfg, err := baseAWSConfig(ctx, s, resolve, 0)
		if err != nil {
			return nil, err
		}
		p := awsprov.NewProviderWithConfig(cfg, s.Name)
		accts, err := p.GetAccounts(ctx)
		if err != nil {
			return nil, fmt.Errorf("connection %s: %w", s.Name, err)
		}
		if s.Method == "gcp_federation" {
			arn := strings.SplitN(s.param("role_arn"), ":", 6)
			if len(arn) != 6 || len(accts) != 1 || accts[0].ID != arn[4] {
				return nil, fmt.Errorf("connection %s: caller does not match requested AWS account", s.Name)
			}
		}
		for _, a := range accts {
			a.Name = s.Name
			res.Providers[a.ID] = p
			res.Accounts = append(res.Accounts, a)
		}
		return res, nil
	}

	// organization: base method comes from base_method (default default_chain).
	base := s
	base.Method = s.param("base_method")
	if base.Method == "" {
		base.Method = "default_chain"
	}
	cfg, err := baseAWSConfig(ctx, base, resolve, 0)
	if err != nil {
		return nil, err
	}
	role := s.param("member_role_name")
	if role == "" {
		role = "FinOpsReader"
		if s.Mode == "write" {
			role = "FinOpsWriter"
		}
	}
	pager := organizations.NewListAccountsPaginator(organizations.NewFromConfig(cfg), &organizations.ListAccountsInput{})
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("connection %s: organizations:ListAccounts: %w", s.Name, err)
		}
		for _, acc := range page.Accounts {
			id := aws.ToString(acc.Id)
			if acc.Status != orgtypes.AccountStatusActive {
				res.Warnings = append(res.Warnings, fmt.Sprintf("account %s skipped: status %s", id, acc.Status))
				continue
			}
			arn := fmt.Sprintf("arn:aws:iam::%s:role/%s", id, role)
			mcfg := assumeRole(cfg, s, arn)
			// Validate eagerly so a failing member is recorded as a warning, not an error.
			if _, err := mcfg.Credentials.Retrieve(ctx); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("account %s: assume %s: %v", id, arn, err))
				continue
			}
			res.Providers[id] = awsprov.NewProviderWithConfig(mcfg, aws.ToString(acc.Name))
			res.Accounts = append(res.Accounts, core.Account{ID: id, Name: aws.ToString(acc.Name), Cloud: core.CloudAWS,
				Metadata: map[string]string{"arn": aws.ToString(acc.Arn)}})
		}
	}
	return res, nil
}
