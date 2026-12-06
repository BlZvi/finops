// Package azure implements the CloudProvider interface for Microsoft Azure.
package azure

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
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

// GetCostData retrieves cost data for an Azure subscription.
func (p *Provider) GetCostData(ctx context.Context, accountID string, filter core.CostFilter) (*core.CostData, error) {
	client, err := armcostmanagement.NewQueryClient(p.credential, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create cost management client: %w", err)
	}

	// Calculate date ranges
	now := time.Now()
	var currentStart, currentEnd, prevStart, prevEnd time.Time

	if filter.TimeRange.Days > 0 {
		currentEnd = now
		currentStart = now.AddDate(0, 0, -filter.TimeRange.Days)
		prevEnd = currentStart
		prevStart = prevEnd.AddDate(0, 0, -filter.TimeRange.Days)
	} else {
		// Current month
		currentStart = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		currentEnd = now
		prevStart = currentStart.AddDate(0, -1, 0)
		prevEnd = currentStart.AddDate(0, 0, -1)
	}

	// Query current period costs grouped by service
	scope := fmt.Sprintf("/subscriptions/%s", accountID)
	granularity := armcostmanagement.GranularityTypeDaily
	queryType := armcostmanagement.ExportTypeActualCost

	queryDef := armcostmanagement.QueryDefinition{
		Type:      &queryType,
		Timeframe: toPtr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{
			From: &currentStart,
			To:   &currentEnd,
		},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: &granularity,
			Aggregation: map[string]*armcostmanagement.QueryAggregation{
				"totalCost": {
					Name:     toPtr("Cost"),
					Function: toPtr(armcostmanagement.FunctionTypeSum),
				},
			},
			Grouping: []*armcostmanagement.QueryGrouping{
				{
					Type: toPtr(armcostmanagement.QueryColumnTypeDimension),
					Name: toPtr("ServiceName"),
				},
			},
		},
	}

	result, err := client.Usage(ctx, scope, queryDef, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to query costs: %w", err)
	}

	costData := &core.CostData{
		AccountID:           accountID,
		CurrentPeriodStart:  currentStart,
		CurrentPeriodEnd:    currentEnd,
		PreviousPeriodStart: prevStart,
		PreviousPeriodEnd:   prevEnd,
		Currency:            "USD",
	}

	// Parse results by column name
	if result.Properties != nil {
		rows, perr := parseUsage(result.Properties.Columns, result.Properties.Rows, "")
		if perr != nil {
			return nil, perr
		}
		totals := map[string]float64{}
		for _, r := range rows {
			costData.CurrentPeriodCost += r.Cost
			if r.Currency != "" {
				costData.Currency = r.Currency
			}
			if r.Service != "" {
				totals[r.Service] += r.Cost
			}
		}
		for svc, c := range totals {
			costData.ServiceCosts = append(costData.ServiceCosts, core.ServiceCost{ServiceName: svc, Cost: c, Currency: costData.Currency})
		}
	}

	return costData, nil
}

// GetTrend retrieves cost trend data.
func (p *Provider) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]core.TrendPoint, error) {
	client, err := armcostmanagement.NewQueryClient(p.credential, nil)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	start := time.Date(now.Year(), now.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)

	scope := fmt.Sprintf("/subscriptions/%s", accountID)
	// Use Daily granularity (Monthly not available in this SDK version)
	granularity := armcostmanagement.GranularityTypeDaily
	queryType := armcostmanagement.ExportTypeActualCost

	queryDef := armcostmanagement.QueryDefinition{
		Type:      &queryType,
		Timeframe: toPtr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{
			From: &start,
			To:   &now,
		},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: &granularity,
			Aggregation: map[string]*armcostmanagement.QueryAggregation{
				"totalCost": {
					Name:     toPtr("Cost"),
					Function: toPtr(armcostmanagement.FunctionTypeSum),
				},
			},
		},
	}

	result, err := client.Usage(ctx, scope, queryDef, nil)
	if err != nil {
		return nil, err
	}

	var trend []core.TrendPoint
	if result.Properties != nil {
		rows, perr := parseUsage(result.Properties.Columns, result.Properties.Rows, "")
		if perr != nil {
			return nil, perr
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
		for _, k := range order {
			trend = append(trend, core.TrendPoint{Period: k, Cost: byMonth[k]})
		}
	}

	return trend, nil
}

// GetBudgets retrieves budgets for an Azure subscription.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	client, err := armconsumption.NewBudgetsClient(p.credential, nil)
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
