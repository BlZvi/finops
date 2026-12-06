package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	// BigQuery jobs run in the export table's project unless the connection says otherwise.
	jobProject := p.projectID
	client, err := bigquery.NewClient(ctx, jobProject, p.opts...)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	q := client.Query("SELECT DATE(usage_start_time) day, service.description service, " +
		"IFNULL(location.region,'global') region, sku.description usage_type, TO_JSON_STRING(labels) labels, " +
		"SUM(cost)+SUM(IFNULL((SELECT SUM(c.amount) FROM UNNEST(credits) c),0)) cost, currency " +
		"FROM `" + p.billingTable + "` WHERE project.id=@project AND DATE(usage_start_time) BETWEEN @from AND @to " +
		"GROUP BY 1,2,3,4,5,7")
	q.Parameters = []bigquery.QueryParameter{
		{Name: "project", Value: accountID},
		{Name: "from", Value: civil.DateOf(from)},
		{Name: "to", Value: civil.DateOf(to)},
	}
	it, err := q.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("bigquery: %w", err)
	}
	keep := map[string]bool{}
	for _, k := range core.CostTagKeys {
		keep[k] = true
	}
	var out []core.CostRow
	for {
		var r bqRow
		err := it.Next(&r)
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("bigquery: %w", err)
		}
		day := time.Date(r.Day.Year, r.Day.Month, r.Day.Day, 0, 0, 0, 0, time.UTC)
		out = append(out, core.CostRow{Day: day, Service: r.Service, Region: r.Region, UsageType: r.UsageType,
			Cost: r.Cost, Currency: r.Currency})
		// labels is a JSON array of {key,value}
		var labels []struct{ Key, Value string }
		if json.Unmarshal([]byte(r.Labels), &labels) == nil {
			for _, l := range labels {
				if keep[l.Key] {
					out = append(out, core.CostRow{Day: day, Service: r.Service, UsageType: "tag:" + l.Key,
						Tags: map[string]string{l.Key: l.Value}, Cost: r.Cost, Currency: r.Currency})
				}
			}
		}
	}
	return out, nil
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

// GetBudgets lists budgets on the project's billing account. If the billing account is
// not readable, falls back to nothing and returns the permission error to the caller.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	bc, err := billing.NewCloudBillingClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer bc.Close()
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
	defer cl.Close()
	var mtd float64
	var cur = "USD"
	if p.billingTable != "" {
		if cd, err := p.GetCostData(ctx, accountID, core.CostFilter{}); err == nil {
			mtd, cur = cd.CurrentPeriodCost, cd.Currency
		}
	}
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
	defer pc.Close()
	pr, err := pc.GetProject(ctx, &resourcemanagerpb.GetProjectRequest{Name: "projects/" + projectID})
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(pr.Name, "projects/")
}
