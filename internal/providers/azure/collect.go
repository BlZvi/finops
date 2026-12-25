package azure

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/consumption/armconsumption"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// parseUsage converts a QueryResult column/row set into CostRows. Columns are read by name.
// tagKey != "" means the TagKey grouping pass: the tag column is named "TagKey"/"TagValue" or the key itself.
func parseUsage(cols []*armcostmanagement.QueryColumn, rows [][]any, tagKey string) ([]core.CostRow, error) {
	idx := map[string]int{}
	for i, c := range cols {
		if c != nil && c.Name != nil {
			idx[strings.ToLower(*c.Name)] = i
		}
	}
	cost, okC := idx["cost"]
	if !okC {
		if v, ok := idx["pretaxcost"]; ok {
			cost, okC = v, true
		}
	}
	date, okD := idx["usagedate"]
	if !okC || !okD {
		return nil, fmt.Errorf("azure usage result missing Cost/UsageDate columns")
	}
	svc, hasSvc := idx["servicename"]
	loc, hasLoc := idx["resourcelocation"]
	cur, hasCur := idx["currency"]
	tagCol, hasTag := idx["tagvalue"]
	if tagKey != "" && !hasTag {
		tagCol, hasTag = idx[strings.ToLower(tagKey)]
	}

	var out []core.CostRow
	for _, row := range rows {
		get := func(i int) any {
			if i < len(row) {
				return row[i]
			}
			return nil
		}
		day, err := parseUsageDate(get(date))
		if err != nil {
			return nil, err
		}
		r := core.CostRow{Day: day, Cost: toFloat(get(cost)), Currency: "USD"}
		if hasSvc {
			r.Service = toString(get(svc))
		}
		if hasLoc && tagKey == "" {
			r.Region = toString(get(loc))
		}
		if hasCur {
			if c := toString(get(cur)); c != "" && c != "<nil>" {
				r.Currency = c
			}
		}
		if tagKey != "" {
			v := ""
			if hasTag {
				v = toString(get(tagCol))
				if v == "<nil>" {
					v = ""
				}
				// Azure returns tags as "key$value" or "key:value" depending on API version
				for _, sep := range []string{"$", ":"} {
					v = strings.TrimPrefix(v, tagKey+sep)
				}
			}
			r.UsageType = "tag:" + tagKey
			r.Tags = map[string]string{tagKey: v}
		}
		out = append(out, r)
	}
	return out, nil
}

func parseUsageDate(v any) (time.Time, error) {
	var s string
	switch x := v.(type) {
	case float64:
		s = strconv.FormatInt(int64(x), 10)
	case int64:
		s = strconv.FormatInt(x, 10)
	case int:
		s = strconv.Itoa(x)
	case string:
		s = x
	default:
		return time.Time{}, fmt.Errorf("unexpected UsageDate %v", v)
	}
	if len(s) >= 10 && s[4] == '-' {
		return time.Parse("2006-01-02", s[:10])
	}
	return time.Parse("20060102", s)
}

// usageNext follows a Cost Management NextLink; the SDK has no pager for Usage.
func (p *Provider) usageNext(ctx context.Context, link string, def armcostmanagement.QueryDefinition) (armcostmanagement.QueryClientUsageResponse, error) {
	var zero armcostmanagement.QueryClientUsageResponse
	ac, err := arm.NewClient("finops-dashboard/azure", "v1.0.0", p.credential, p.clientOpts)
	if err != nil {
		return zero, err
	}
	req, err := runtime.NewRequest(ctx, http.MethodPost, link)
	if err != nil {
		return zero, err
	}
	if err := runtime.MarshalAsJSON(req, def); err != nil {
		return zero, err
	}
	resp, err := ac.Pipeline().Do(req)
	if err != nil {
		return zero, err
	}
	if !runtime.HasStatusCode(resp, http.StatusOK) {
		return zero, runtime.NewResponseError(resp)
	}
	if err := runtime.UnmarshalAsJSON(resp, &zero.QueryResult); err != nil {
		return zero, err
	}
	return zero, nil
}

func (p *Provider) usage(ctx context.Context, accountID string, from, to time.Time, groups []*armcostmanagement.QueryGrouping, visit func(*armcostmanagement.QueryProperties) error) error {
	client, err := armcostmanagement.NewQueryClient(p.credential, p.clientOpts)
	if err != nil {
		return err
	}
	scope := "/subscriptions/" + accountID
	end := to.Add(24*time.Hour - time.Second)

	def := armcostmanagement.QueryDefinition{
		Type:       toPtr(exportType()),
		Timeframe:  toPtr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{From: &from, To: &end},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: toPtr(armcostmanagement.GranularityTypeDaily),
			Aggregation: map[string]*armcostmanagement.QueryAggregation{
				"Cost": {Name: toPtr("Cost"), Function: toPtr(armcostmanagement.FunctionTypeSum)},
			},
			Grouping: groups,
		},
	}
	res, err := client.Usage(ctx, scope, def, nil)
	for {
		if err != nil {
			return err
		}
		if res.Properties == nil {
			return nil
		}
		if err := visit(res.Properties); err != nil {
			return err
		}
		next := res.Properties.NextLink
		if next == nil || *next == "" {
			return nil
		}
		// Follow NextLink by re-issuing with the skiptoken the link carries.
		res, err = p.usageNext(ctx, *next, def)
	}
}

// CollectDaily implements core.CostCollector.
func (p *Provider) CollectDaily(ctx context.Context, accountID string, from, to time.Time) ([]core.CostRow, error) {
	return p.CollectDailyTags(ctx, accountID, from, to, true)
}

// CollectDailyTags implements core.TagGatedCollector. Cost Management limits queries per scope and
// per tenant, and every tag key is one more query, so most scheduled runs skip them.
func (p *Provider) CollectDailyTags(ctx context.Context, accountID string, from, to time.Time, withTags bool) ([]core.CostRow, error) {
	run := func(groups []*armcostmanagement.QueryGrouping, tagKey string) ([]core.CostRow, error) {
		var rows []core.CostRow
		err := p.usage(ctx, accountID, from, to, groups, func(page *armcostmanagement.QueryProperties) error {
			part, err := parseUsage(page.Columns, page.Rows, tagKey)
			rows = append(rows, part...)
			return err
		})
		return rows, err
	}
	dim := func(n string) *armcostmanagement.QueryGrouping {
		return &armcostmanagement.QueryGrouping{Type: toPtr(armcostmanagement.QueryColumnTypeDimension), Name: toPtr(n)}
	}
	rows, err := run([]*armcostmanagement.QueryGrouping{dim("ServiceName"), dim("ResourceLocation")}, "")
	if err != nil {
		return nil, fmt.Errorf("azure cost query: %w", err)
	}
	if !withTags {
		return rows, nil
	}
	for _, k := range core.CostTagKeys {
		part, err := run([]*armcostmanagement.QueryGrouping{dim("ServiceName"),
			{Type: toPtr(armcostmanagement.QueryColumnTypeTagKey), Name: toPtr(k)}}, k)
		if err != nil {
			return nil, fmt.Errorf("azure cost query tag %s: %w", k, err)
		}
		rows = append(rows, part...)
	}
	return rows, nil
}

func budgetFromAPI(b *armconsumption.Budget) core.Budget {
	out := core.Budget{Currency: "USD"}
	if b.Name != nil {
		out.Name = *b.Name
	}
	if b.Properties != nil {
		if b.Properties.Amount != nil {
			out.Limit = *b.Properties.Amount
		}
		if b.Properties.CurrentSpend != nil && b.Properties.CurrentSpend.Amount != nil {
			out.Actual = *b.Properties.CurrentSpend.Amount
			if b.Properties.CurrentSpend.Unit != nil {
				out.Currency = *b.Properties.CurrentSpend.Unit
			}
		}
		if b.Properties.ForecastSpend != nil && b.Properties.ForecastSpend.Amount != nil {
			f := *b.Properties.ForecastSpend.Amount
			out.Forecast = &f
		}
	}
	return out
}
