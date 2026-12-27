package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	billing "cloud.google.com/go/billing/apiv1"
	"cloud.google.com/go/billing/apiv1/billingpb"
	budgets "cloud.google.com/go/billing/budgets/apiv1"
	budgetspb "cloud.google.com/go/billing/budgets/apiv1/budgetspb"
	"cloud.google.com/go/civil"
	resourcemanager "cloud.google.com/go/resourcemanager/apiv3"
	"cloud.google.com/go/resourcemanager/apiv3/resourcemanagerpb"
	"google.golang.org/api/iterator"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// ErrNoBillingTable is returned when no BigQuery billing export is configured.
var ErrNoBillingTable = errors.New("gcp billing_export_table not configured")

var tableRe = regexp.MustCompile("^[A-Za-z0-9_.:-]+$")

type bqRow struct {
	Project   string     `bigquery:"project_id"`
	Day       civil.Date `bigquery:"day"`
	Service   string     `bigquery:"service"`
	Region    string     `bigquery:"region"`
	UsageType string     `bigquery:"usage_type"`
	Labels    string     `bigquery:"labels"`
	Cost      float64    `bigquery:"cost"`
	Currency  string     `bigquery:"currency"`
}

// CollectDaily implements core.CostCollector over the standard billing export.
func (p *Provider) CollectDaily(ctx context.Context, accountID string, from, to time.Time) ([]core.CostRow, error) {
	if p.billingTable == "" {
		return nil, ErrNoBillingTable
	}
	if !tableRe.MatchString(p.billingTable) {
		return nil, fmt.Errorf("invalid billing_export_table %q", p.billingTable)
	}
	return p.export.shared(accountID, windowKey("daily", from, to), func(projects []string) (map[string][]core.CostRow, error) {
		return p.queryDaily(ctx, projects, from, to)
	})
}

func (p *Provider) queryDaily(ctx context.Context, projects []string, from, to time.Time) (map[string][]core.CostRow, error) {
	client, err := bigquery.NewClient(ctx, p.jobProject, p.opts...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	filter, params := partitionFilter(p.partitionColumn(ctx, client), from)
	// Only the collected labels are grouped on: the full set would return a row per workload.
	it, err := p.read(ctx, client, bigquery.QueryConfig{
		Q: "SELECT project.id project_id, DATE(usage_start_time) day, IFNULL(service.description,'Other') service, " +
			"IFNULL(location.region,'global') region, IFNULL(sku.description,'') usage_type, " +
			"TO_JSON_STRING(ARRAY(SELECT AS STRUCT l.key, l.value FROM UNNEST(labels) l WHERE l.key IN UNNEST(@keys) ORDER BY l.key, l.value)) labels, " +
			"SUM(cost)+SUM(IFNULL((SELECT SUM(c.amount) FROM UNNEST(credits) c),0)) cost, currency " +
			"FROM `" + p.billingTable + "` WHERE project.id IN UNNEST(@projects) AND DATE(usage_start_time) BETWEEN @from AND @to" + filter +
			" GROUP BY 1,2,3,4,5,6,8",
		Parameters: append(append(windowParams(projects, from, to), bigquery.QueryParameter{Name: "keys", Value: labelKeys(core.CostTagKeys)}), params...),
	})
	if err != nil {
		return nil, err
	}
	out := map[string][]core.CostRow{}
	for {
		var r bqRow
		err := it.Next(&r)
		if err == iterator.Done {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("bigquery: %w", err)
		}
		day := r.Day.In(time.UTC)
		out[r.Project] = append(out[r.Project], core.CostRow{Day: day, Service: r.Service, Region: r.Region, UsageType: r.UsageType,
			Cost: r.Cost, Currency: r.Currency})
		var labels []struct{ Key, Value string }
		if err := json.Unmarshal([]byte(r.Labels), &labels); err != nil {
			return nil, fmt.Errorf("bigquery labels: %w", err)
		}
		for _, l := range labels {
			l.Key = tagKey(core.CostTagKeys, l.Key)
			out[r.Project] = append(out[r.Project], core.CostRow{Day: day, Service: r.Service, UsageType: "tag:" + l.Key,
				Tags: map[string]string{l.Key: l.Value}, Cost: r.Cost, Currency: r.Currency})
		}
	}
}

// labelKeys adds the lowercase form of each configured key: GCP labels are always lowercase, so
// "Team" could never match otherwise.
func labelKeys(keys []string) []string {
	out := slices.Clone(keys)
	for _, k := range keys {
		if l := strings.ToLower(k); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// tagKey returns the configured spelling of a label key, so one team adds up across clouds.
func tagKey(keys []string, label string) string {
	if i := slices.IndexFunc(keys, func(k string) bool { return strings.ToLower(k) == label }); i >= 0 && !slices.Contains(keys, label) {
		return keys[i]
	}
	return label
}

// withoutTags drops tag breakdown rows to avoid double counting.
func withoutTags(rows []core.CostRow) []core.CostRow {
	out := rows[:0:0]
	for _, r := range rows {
		if len(r.UsageType) < 4 || r.UsageType[:4] != "tag:" {
			out = append(out, r)
		}
	}
	return out
}

// GetCostData aggregates the billing export for the current/previous period.
func (p *Provider) GetCostData(ctx context.Context, accountID string, filter core.CostFilter) (*core.CostData, error) {
	now := time.Now().UTC()
	var cs, ce, ps, pe time.Time
	if filter.TimeRange.Days > 0 {
		ce = now
		cs = now.AddDate(0, 0, -filter.TimeRange.Days)
		pe = cs.AddDate(0, 0, -1)
		ps = pe.AddDate(0, 0, -filter.TimeRange.Days)
	} else {
		cs = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		ce = now
		ps = cs.AddDate(0, -1, 0)
		pe = cs.AddDate(0, 0, -1)
	}
	rows, err := p.CollectDaily(ctx, accountID, ps, ce)
	if err != nil {
		return nil, err
	}
	rows = withoutTags(rows)
	cd := &core.CostData{AccountID: accountID, Currency: "USD", CurrentPeriodStart: cs, CurrentPeriodEnd: ce,
		PreviousPeriodStart: ps, PreviousPeriodEnd: pe}
	svc := map[string]float64{}
	for _, r := range rows {
		if r.Currency != "" {
			cd.Currency = r.Currency
		}
		if !r.Day.Before(cs) {
			cd.CurrentPeriodCost += r.Cost
			svc[r.Service] += r.Cost
		} else {
			cd.PreviousPeriodCost += r.Cost
		}
	}
	for s, c := range svc {
		cd.ServiceCosts = append(cd.ServiceCosts, core.ServiceCost{ServiceName: s, Cost: c, Currency: cd.Currency})
	}
	sort.Slice(cd.ServiceCosts, func(i, j int) bool { return cd.ServiceCosts[i].Cost > cd.ServiceCosts[j].Cost })
	if cd.PreviousPeriodCost > 0 {
		pc := (cd.CurrentPeriodCost - cd.PreviousPeriodCost) / cd.PreviousPeriodCost * 100
		cd.PercentChange = &pc
	}
	return cd, nil
}

// GetTrend aggregates the billing export by month.
func (p *Provider) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]core.TrendPoint, error) {
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	rows, err := p.CollectDaily(ctx, accountID, start, now)
	if err != nil {
		return nil, err
	}
	by := map[string]float64{}
	for _, r := range withoutTags(rows) {
		by[r.Day.Format("2006-01")] += r.Cost
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]core.TrendPoint, 0, len(keys))
	for _, k := range keys {
		out = append(out, core.TrendPoint{Period: k, Cost: by[k]})
	}
	return out, nil
}

// GetBudgets lists budgets on the project's billing account, reading the month-to-date spend from
// the billing export.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	var mtd float64
	cur := "USD"
	if p.billingTable != "" {
		if cd, err := p.GetCostData(ctx, accountID, core.CostFilter{}); err == nil {
			mtd, cur = cd.CurrentPeriodCost, cd.Currency
		}
	}
	return p.BudgetsForSpend(ctx, accountID, mtd, cur)
}

// BudgetsForSpend implements core.SpendBudgeter: like GetBudgets, for a caller that already knows
// the month-to-date spend, so the billing export is not scanned again.
func (p *Provider) BudgetsForSpend(ctx context.Context, accountID string, mtd float64, cur string) ([]core.Budget, error) {
	bc, err := billing.NewCloudBillingClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = bc.Close() }()
	info, err := bc.GetProjectBillingInfo(ctx, &billingpb.GetProjectBillingInfoRequest{Name: "projects/" + accountID})
	if err != nil {
		return nil, err
	}
	if !info.BillingEnabled || info.BillingAccountName == "" {
		return []core.Budget{}, nil
	}
	cl, err := budgets.NewBudgetClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	var num string
	out := []core.Budget{}
	it := cl.ListBudgets(ctx, &budgetspb.ListBudgetsRequest{Parent: info.BillingAccountName})
	for {
		b, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return out, err
		}
		// Keep account-wide budgets and budgets scoped to this project (by id or number).
		if f := b.GetBudgetFilter(); f != nil && len(f.Projects) > 0 {
			if num == "" {
				num = p.ProjectNumber(ctx, accountID)
			}
			match := false
			for _, pr := range f.Projects {
				if pr == "projects/"+accountID || (num != "" && pr == "projects/"+num) {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		bud := core.Budget{Name: b.DisplayName, Currency: cur, Actual: mtd}
		if sa := b.GetAmount().GetSpecifiedAmount(); sa != nil {
			bud.Limit = float64(sa.Units) + float64(sa.Nanos)/1e9
			if sa.CurrencyCode != "" {
				bud.Currency = sa.CurrencyCode
			}
		}
		out = append(out, bud)
	}
	return out, nil
}

// ProjectNumber resolves the numeric project number ("" if not permitted).
func (p *Provider) ProjectNumber(ctx context.Context, projectID string) string {
	pc, err := resourcemanager.NewProjectsClient(ctx, p.clientOptions()...)
	if err != nil {
		return ""
	}
	defer func() { _ = pc.Close() }()
	pr, err := pc.GetProject(ctx, &resourcemanagerpb.GetProjectRequest{Name: "projects/" + projectID})
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(pr.Name, "projects/")
}
