// Package azure implements the CloudProvider interface for Microsoft Azure.
package azure

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/consumption/armconsumption"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Provider implements core.CloudProvider for Azure.
type Provider struct {
	subscriptionID string
	tenantID       string
	credential     azcore.TokenCredential
	clientOpts     *arm.ClientOptions // nil outside tests
}

// AuthConfig contains Azure authentication configuration.
type AuthConfig struct {
	SubscriptionID string // Azure Subscription ID
	TenantID       string // Azure Tenant ID (optional for some auth methods)
	ClientID       string // Service Principal Client ID
	ClientSecret   string // Service Principal Client Secret
	// If ClientID/Secret not provided, uses DefaultAzureCredential (CLI, Managed Identity, etc.)
}

// NewProvider creates a new Azure provider.
func NewProvider(ctx context.Context, cfg AuthConfig) (*Provider, error) {
	var cred azcore.TokenCredential
	var err error

	if cfg.ClientID != "" && cfg.ClientSecret != "" {
		// Service Principal authentication
		cred, err = azidentity.NewClientSecretCredential(cfg.TenantID, cfg.ClientID, cfg.ClientSecret, nil)
	} else {
		// Default credential chain (Azure CLI, Managed Identity, etc.)
		cred, err = azidentity.NewDefaultAzureCredential(nil)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to create Azure credential: %w", err)
	}

	p := NewProviderWithCredential(cred, cfg.SubscriptionID)
	p.tenantID = cfg.TenantID
	return p, nil
}

// NewProviderWithCredential creates an Azure provider from an existing credential.
func NewProviderWithCredential(cred azcore.TokenCredential, subscriptionID string) *Provider {
	return &Provider{subscriptionID: subscriptionID, credential: cred}
}

// Cloud returns the cloud provider type.
func (p *Provider) Cloud() core.Cloud {
	return core.CloudAzure
}

// GetAccounts returns accessible Azure subscriptions.
func (p *Provider) GetAccounts(ctx context.Context) ([]core.Account, error) {
	if p.subscriptionID != "" {
		return []core.Account{
			{
				ID:    p.subscriptionID,
				Name:  p.subscriptionID,
				Cloud: core.CloudAzure,
			},
		}, nil
	}

	return nil, fmt.Errorf("azure_subscription_id is required")
}

// serviceCosts returns daily cost by service for the inclusive days from..to.
func (p *Provider) serviceCosts(ctx context.Context, accountID string, from, to time.Time) ([]core.CostRow, error) {
	var out []core.CostRow
	err := p.usage(ctx, accountID, from, to, []*armcostmanagement.QueryGrouping{
		{Type: toPtr(armcostmanagement.QueryColumnTypeDimension), Name: toPtr("ServiceName")},
	}, func(page *armcostmanagement.QueryProperties) error {
		rows, err := parseUsage(page.Columns, page.Rows, "")
		out = append(out, rows...)
		return err
	})
	return out, err
}

// GetCostData retrieves cost data for an Azure subscription.
func (p *Provider) GetCostData(ctx context.Context, accountID string, filter core.CostFilter) (*core.CostData, error) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	var cd core.CostData
	cd.AccountID, cd.Currency, cd.CurrentPeriodEnd = accountID, "USD", today
	if d := filter.TimeRange.Days; d > 0 {
		cd.CurrentPeriodStart = today.AddDate(0, 0, -d)
		cd.PreviousPeriodEnd = cd.CurrentPeriodStart.AddDate(0, 0, -1)
		cd.PreviousPeriodStart = cd.PreviousPeriodEnd.AddDate(0, 0, -d)
	} else {
		cd.CurrentPeriodStart = today.AddDate(0, 0, 1-today.Day())
		cd.PreviousPeriodEnd = cd.CurrentPeriodStart.AddDate(0, 0, -1)
		cd.PreviousPeriodStart = cd.CurrentPeriodStart.AddDate(0, -1, 0)
	}

	cur, err := p.serviceCosts(ctx, accountID, cd.CurrentPeriodStart, cd.CurrentPeriodEnd)
	if err != nil {
		return nil, fmt.Errorf("failed to query costs: %w", err)
	}
	prev, err := p.serviceCosts(ctx, accountID, cd.PreviousPeriodStart, cd.PreviousPeriodEnd)
	if err != nil {
		return nil, fmt.Errorf("failed to query previous period costs: %w", err)
	}
	totals := map[string]float64{}
	for _, r := range cur {
		cd.CurrentPeriodCost += r.Cost
		cd.Currency = r.Currency
		if r.Service != "" {
			totals[r.Service] += r.Cost
		}
	}
	for svc, c := range totals {
		cd.ServiceCosts = append(cd.ServiceCosts, core.ServiceCost{ServiceName: svc, Cost: c, Currency: cd.Currency})
	}
	for _, r := range prev {
		cd.PreviousPeriodCost += r.Cost
	}
	if cd.PreviousPeriodCost > 0 {
		change := (cd.CurrentPeriodCost - cd.PreviousPeriodCost) / cd.PreviousPeriodCost * 100
		cd.PercentChange = &change
	}
	return &cd, nil
}

// GetTrend retrieves cost trend data.
func (p *Provider) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]core.TrendPoint, error) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	start := time.Date(today.Year(), today.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	rows, err := p.serviceCosts(ctx, accountID, start, today)
	if err != nil {
		return nil, err
	}
	byMonth := map[string]float64{}
	var order []string
	for _, r := range rows {
		k := r.Day.Format("2006-01")
		if _, ok := byMonth[k]; !ok {
			order = append(order, k)
		}
		byMonth[k] += r.Cost
	}
	sort.Strings(order)
	var trend []core.TrendPoint
	for _, k := range order {
		trend = append(trend, core.TrendPoint{Period: k, Cost: byMonth[k]})
	}
	return trend, nil
}

// GetBudgets retrieves budgets for an Azure subscription.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	client, err := armconsumption.NewBudgetsClient(p.credential, p.clientOpts)
	if err != nil {
		return nil, err
	}
	pager := client.NewListPager("/subscriptions/"+accountID, nil)
	out := []core.Budget{}
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range page.Value {
			out = append(out, budgetFromAPI(b))
		}
	}
	return out, nil
}

// Helper functions
func toPtr[T any](v T) *T {
	return &v
}

func toFloat(v interface{}) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case float32:
		return float64(val)
	case int:
		return float64(val)
	case int64:
		return float64(val)
	default:
		return 0
	}
}

func toString(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// Credential returns the underlying token credential.
func (p *Provider) Credential() azcore.TokenCredential { return p.credential }
