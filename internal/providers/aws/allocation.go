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

// Cost Explorer allows two group keys. Enumerate project (optionally service)
// partitions, then query owner AND ttl inside each. Only detail rows are spend.
func (p *Provider) CollectAllocations(ctx context.Context, account string, from, to time.Time, k core.AllocationKeys) ([]core.CostRow, error) {
	client := costexplorer.NewFromConfig(p.cfg)
	scope := types.Expression{Dimensions: &types.DimensionValues{Key: types.DimensionLinkedAccount, Values: []string{account}}}
	tag := func(key string) types.GroupDefinition {
		return types.GroupDefinition{Type: types.GroupDefinitionTypeTag, Key: aws.String(key)}
	}
	requests := 0
	query := func(filter *types.Expression, groups []types.GroupDefinition, visit func(time.Time, string, float64, []string) error) error {
		in := &costexplorer.GetCostAndUsageInput{
			Filter: filter, GroupBy: groups, Metrics: []string{ceMetric()}, Granularity: types.GranularityDaily,
			TimePeriod: &types.DateInterval{Start: aws.String(from.Format(time.DateOnly)), End: aws.String(to.AddDate(0, 0, 1).Format(time.DateOnly))},
		}
		seen := map[string]bool{}
		for {
			if k.Services && requests >= 200 {
				return fmt.Errorf("cost explorer: service allocation reached 200 pages, shorten the time window")
			}
			if err := beforeCE(ctx); err != nil {
				return err
			}
			requests++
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
					if len(g.Keys) != len(groups) {
						return fmt.Errorf("cost explorer: incomplete allocation group")
					}
					m := g.Metrics[ceMetric()]
					amount, err := strconv.ParseFloat(aws.ToString(m.Amount), 64)
					if err != nil || aws.ToString(m.Unit) == "" || math.IsNaN(amount) || math.IsInf(amount, 0) {
						return fmt.Errorf("cost explorer: invalid amount or currency")
					}
					values := make([]string, len(groups))
					for i, group := range groups {
						if group.Type == types.GroupDefinitionTypeDimension {
							if strings.TrimSpace(g.Keys[i]) == "" {
								return fmt.Errorf("cost explorer: missing service")
							}
							values[i] = g.Keys[i]
							continue
						}
						key := *group.Key
						v, ok := strings.CutPrefix(g.Keys[i], key+"$")
						if !ok {
							return fmt.Errorf("cost explorer: expected tag %s", key)
						}
						values[i] = v
					}
					if err := visit(day, *m.Unit, amount, values); err != nil {
						return err
					}
				}
			}
			if aws.ToString(page.NextPageToken) == "" {
				return nil
			}
			if seen[*page.NextPageToken] {
				return fmt.Errorf("cost explorer: repeated allocation page token")
			}
			seen[*page.NextPageToken] = true
			in.NextPageToken = page.NextPageToken
		}
	}
	type partition struct{ project, service string }
	type bucket struct {
		partition
		day      time.Time
		currency string
	}
	outer := []types.GroupDefinition{tag(k.Project)}
	if k.Services {
		outer = append(outer, types.GroupDefinition{Type: types.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")})
	}
	balances := map[bucket]float64{}
	parts := map[partition]bool{}
	projects := map[string]bool{}
	err := query(&scope, outer, func(d time.Time, c string, cost float64, v []string) error {
		part := partition{project: v[0]}
		if k.Services {
			part.service = v[1]
		}
		parts[part] = true
		projects[v[0]] = true
		// Bound the number of billed follow-up queries before issuing any.
		if len(parts) > 100 {
			return fmt.Errorf("cost explorer: more than 100 allocation partitions, check project_key and allocation_services")
		}
		balances[bucket{part, d, c}] += cost
		return nil
	})
	if err != nil {
		return nil, err
	}
	names := []string{}
	for name := range projects {
		if name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	order := make([]partition, 0, len(parts))
	for part := range parts {
		order = append(order, part)
	}
	slices.SortFunc(order, func(a, b partition) int {
		if a.project == b.project {
			return strings.Compare(a.service, b.service)
		}
		if a.project == "" {
			return 1
		}
		if b.project == "" {
			return -1
		}
		return strings.Compare(a.project, b.project)
	})
	detail := []types.GroupDefinition{tag(k.Owner), tag(k.TTL)}
	var rows []core.CostRow
	matched := map[bucket]bool{}
	for _, part := range order {
		filters := []types.Expression{scope}
		filter := &scope
		if len(projects) > 1 {
			match := types.Expression{Tags: &types.TagValues{Key: &k.Project, Values: []string{part.project}}}
			if part.project == "" {
				// Include both absent tags and explicit empty values.
				match = types.Expression{Not: &types.Expression{Tags: &types.TagValues{Key: &k.Project, Values: names}}}
			}
			filters = append(filters, match)
		}
		if k.Services {
			filters = append(filters, types.Expression{Dimensions: &types.DimensionValues{
				Key: types.DimensionService, Values: []string{part.service},
			}})
		}
		if len(filters) > 1 {
			filter = &types.Expression{And: filters}
		}
		err := query(filter, detail, func(d time.Time, c string, cost float64, v []string) error {
			b := bucket{part, d, c}
			if _, ok := balances[b]; !ok {
				return fmt.Errorf("cost explorer: unexpected allocation day or currency, retry")
			}
			balances[b] -= cost
			matched[b] = true
			row := core.AllocationRow(d, c, cost, v[0], part.project, v[1])
			if k.Services {
				row.Service = part.service
			}
			rows = append(rows, row)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for b, diff := range balances {
		if !matched[b] || math.Abs(diff) > 0.00001 {
			return nil, fmt.Errorf("cost explorer allocation totals changed during sync, retry")
		}
	}
	return rows, nil
}
