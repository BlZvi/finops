package connect

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/managementgroups/armmanagementgroups"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armsubscriptions"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/BlZvi/finops-dashboard/internal/core"
	azprov "github.com/BlZvi/finops-dashboard/internal/providers/azure"
)

const azureExchangeAudience = "api://AzureADTokenExchange"

func azureCredential(ctx context.Context, s Spec) (azcore.TokenCredential, error) {
	switch s.Method {
	case "client_secret":
		if err := s.require("tenant_id", "client_id"); err != nil {
			return nil, err
		}
		if err := s.requireSecret("client_secret"); err != nil {
			return nil, err
		}
		c, err := azidentity.NewClientSecretCredential(s.param("tenant_id"), s.param("client_id"), s.Secret["client_secret"], nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "client_certificate":
		if err := s.require("tenant_id", "client_id"); err != nil {
			return nil, err
		}
		if err := s.requireSecret("certificate_pem"); err != nil {
			return nil, err
		}
		var pw []byte
		if v := s.Secret["certificate_password"]; v != "" {
			pw = []byte(v)
		}
		certs, key, err := azidentity.ParseCertificates([]byte(s.Secret["certificate_pem"]), pw)
		if err != nil {
			return nil, err
		}
		c, err := azidentity.NewClientCertificateCredential(s.param("tenant_id"), s.param("client_id"), certs, key, nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "managed_identity":
		o := &azidentity.ManagedIdentityCredentialOptions{}
		if v := s.param("client_id"); v != "" {
			o.ID = azidentity.ClientID(v)
		}
		c, err := azidentity.NewManagedIdentityCredential(o)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "workload_identity":
		c, err := azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
			TenantID: s.param("tenant_id"), ClientID: s.param("client_id"), TokenFilePath: s.param("token_file")})
		if err != nil {
			return nil, err
		}
		return c, nil
	case "federated_aws", "federated_gcp":
		if err := s.require("tenant_id", "client_id"); err != nil {
			return nil, err
		}
		assert := awsAssertion
		if s.Method == "federated_gcp" {
			assert = gcpAssertion
		}
		c, err := azidentity.NewClientAssertionCredential(s.param("tenant_id"), s.param("client_id"),
			func(ctx context.Context) (string, error) { return assert(ctx, s) }, nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "azure_cli":
		c, err := azidentity.NewAzureCLICredential(nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	case "default":
		c, err := azidentity.NewDefaultAzureCredential(nil)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	return nil, fmt.Errorf("connection %s: unknown azure method %s", s.Name, s.Method)
}

func awsAssertion(ctx context.Context, s Spec) (string, error) {
	cfg, err := loadAWS(ctx, s)
	if err != nil {
		return "", err
	}
	out, err := sts.NewFromConfig(cfg).GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{
		Audience: []string{azureExchangeAudience}, SigningAlgorithm: aws.String("RS256")})
	if err != nil {
		return "", fmt.Errorf("federated_aws unsupported in this account: %w", err)
	}
	return aws.ToString(out.WebIdentityToken), nil
}

func gcpAssertion(ctx context.Context, s Spec) (string, error) {
	ts, err := googleIDTokenSource(ctx, azureExchangeAudience, s.param("service_account"))
	if err != nil {
		return "", err
	}
	t, err := ts.Token()
	if err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

func buildAzure(ctx context.Context, s Spec) (*Result, error) {
	cred, err := azureCredential(ctx, s)
	if err != nil {
		return nil, err
	}
	res := &Result{Providers: map[string]core.CloudProvider{}}
	add := func(id, name string) {
		res.Providers[id] = azprov.NewProviderWithCredential(cred, id)
		res.Accounts = append(res.Accounts, core.Account{ID: id, Name: name, Cloud: core.CloudAzure})
	}
	if !s.Discover {
		if err := s.require("subscription_id"); err != nil {
			return nil, err
		}
		add(s.param("subscription_id"), s.param("subscription_id"))
		return res, nil
	}

	var allow map[string]bool
	if mg := s.param("management_group"); mg != "" {
		mc, err := armmanagementgroups.NewClient(cred, nil)
		if err != nil {
			return nil, err
		}
		allow = map[string]bool{}
		pager := mc.NewGetDescendantsPager(mg, nil)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("connection %s: management group %s: %w", s.Name, mg, err)
			}
			for _, d := range page.Value {
				if d.Type != nil && strings.HasSuffix(strings.ToLower(*d.Type), "/subscriptions") && d.Name != nil {
					allow[strings.ToLower(*d.Name)] = true
				}
			}
		}
	}
	sc, err := armsubscriptions.NewClient(cred, nil)
	if err != nil {
		return nil, err
	}
	pager := sc.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("connection %s: list subscriptions: %w", s.Name, err)
		}
		for _, sub := range page.Value {
			if sub.SubscriptionID == nil {
				continue
			}
			if allow != nil && !allow[strings.ToLower(*sub.SubscriptionID)] {
				continue
			}
			if sub.State != nil && *sub.State != armsubscriptions.SubscriptionStateEnabled && *sub.State != armsubscriptions.SubscriptionStateWarned {
				res.Warnings = append(res.Warnings, fmt.Sprintf("subscription %s skipped: state %s", *sub.SubscriptionID, *sub.State))
				continue
			}
			name := *sub.SubscriptionID
			if sub.DisplayName != nil {
				name = *sub.DisplayName
			}
			add(*sub.SubscriptionID, name)
		}
	}
	return res, nil
}
