package aws

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Cost Explorer allows two group keys. First enumerate the project partitions,
// then group by owner AND ttl inside each. Never join independent cost totals.
func (p *Provider) CollectAllocations(ctx context.Context, account string, from, to time.Time, k core.AllocationKeys) ([]core.CostRow, error) {
	client := costexplorer.NewFromConfig(p.cfg)
	scope := types.Expression{Dimensions: &types.DimensionValues{Key: types.DimensionLinkedAccount, Values: []string{account}}}
	query := func(filter *types.Expression, tags []string, visit func(time.Time, string, float64, []string)) error {
		in := &costexplorer.GetCostAndUsageInput{
			Filter: filter, Metrics: []string{ceMetric()}, Granularity: types.GranularityDaily,
			TimePeriod: &types.DateInterval{Start: aws.String(from.Format(time.DateOnly)), End: aws.String(to.AddDate(0, 0, 1).Format(time.DateOnly))},
		}
		for _, tag := range tags {
			in.GroupBy = append(in.GroupBy, types.GroupDefinition{Type: types.GroupDefinitionTypeTag, Key: aws.String(tag)})
		}
		for {
			if err := beforeCE(ctx); err != nil {
				return err
			}
			page, err := client.GetCostAndUsage(ctx, in)
			if err != nil {
				return fmt.Errorf("cost explorer allocation: %w", err)
			}
			for _, period := range page.ResultsByTime {
				if period.TimePeriod == nil {
					return fmt.Errorf("cost explorer: missing time period")
				}
				day, err := time.Parse(time.DateOnly, aws.ToString(period.TimePeriod.Start))
				if err != nil {
					return err
				}
				for _, g := range period.Groups {
					if len(g.Keys) != len(tags) {
						return fmt.Errorf("cost explorer: incomplete tag group")
					}
					m := g.Metrics[ceMetric()]
					amount, err := strconv.ParseFloat(aws.ToString(m.Amount), 64)
					if err != nil || aws.ToString(m.Unit) == "" || math.IsNaN(amount) || math.IsInf(amount, 0) {
						return fmt.Errorf("cost explorer: invalid amount or currency")
					}
					values := make([]string, len(tags))
					for i, key := range tags {
						v, ok := strings.CutPrefix(g.Keys[i], key+"$")
						if !ok {
							return fmt.Errorf("cost explorer: expected tag %s", key)
						}
						values[i] = v
					}
					visit(day, *m.Unit, amount, values)
				}
			}
			if aws.ToString(page.NextPageToken) == "" {
				return nil
			}
			in.NextPageToken = page.NextPageToken
		}
	}
	type partition struct {
		day               time.Time
		currency, project string
	}
	balances := map[partition]float64{}
	projects := map[string]bool{}
	err := query(&scope, []string{k.Project}, func(d time.Time, c string, cost float64, v []string) {
		projects[v[0]] = true
		balances[partition{d, c, v[0]}] += cost
	})
	if err != nil {
		return nil, err
	}
	// Limit fan-out if a high-cardinality key was configured by mistake.
	if len(projects) > 100 {
		return nil, fmt.Errorf("cost explorer: more than 100 project groups, check project_key before making additional billed requests")
	}
	names := []string{}
	for name := range projects {
		if name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	order := slices.Clone(names)
	if projects[""] {
		order = append(order, "")
	}
	var rows []core.CostRow
	for _, project := range order {
		filter := &scope
		if len(projects) > 1 {
			match := types.Expression{Tags: &types.TagValues{Key: &k.Project, Values: []string{project}}}
			if project == "" {
				// Include both absent tags and explicit empty values.
				match = types.Expression{Not: &types.Expression{Tags: &types.TagValues{Key: &k.Project, Values: names}}}
			}
			filter = &types.Expression{And: []types.Expression{scope, match}}
		}
		err := query(filter, []string{k.Owner, k.TTL}, func(d time.Time, c string, cost float64, v []string) {
			balances[partition{d, c, project}] -= cost
			rows = append(rows, core.AllocationRow(d, c, cost, v[0], project, v[1]))
		})
		if err != nil {
			return nil, err
		}
	}
	for _, diff := range balances {
		if math.Abs(diff) > 0.00001 {
			return nil, fmt.Errorf("cost explorer project and owner totals changed during sync, retry")
		}
	}
	return rows, nil
}
