package aws

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// costPeriods returns the current and previous period. Ends are exclusive, as Cost Explorer
// expects. days == 0 compares this month, including today, with the whole previous month.
func costPeriods(now time.Time, days int) (curStart, curEnd, prevStart, prevEnd time.Time) {
	today := now.Truncate(24 * time.Hour)
	if days > 0 {
		curStart = today.AddDate(0, 0, -days)
		return curStart, today, curStart.AddDate(0, 0, -days), curStart
	}
	curStart = today.AddDate(0, 0, 1-today.Day())
	return curStart, today.AddDate(0, 0, 1), curStart.AddDate(0, -1, 0), curStart
}

// GetCostData retrieves cost data for an AWS account.
func (p *Provider) GetCostData(ctx context.Context, accountID string, filter core.CostFilter) (*core.CostData, error) {
	client := costexplorer.NewFromConfig(p.cfg)

	currentStart, currentEnd, prevStart, prevEnd := costPeriods(time.Now().UTC(), filter.TimeRange.Days)

	// Build tag filter if specified
	var ceFilter *types.Expression
	if len(filter.Tags) > 0 {
		var tagFilters []types.Expression
		for k, v := range filter.Tags {
			tagFilters = append(tagFilters, types.Expression{
				Tags: &types.TagValues{
					Key:    aws.String(k),
					Values: []string{v},
				},
			})
		}
		if len(tagFilters) == 1 {
			ceFilter = &tagFilters[0]
		} else {
			ceFilter = &types.Expression{
				And: tagFilters,
			}
		}
	}

	// Get current period cost by service
	currentInput := &costexplorer.GetCostAndUsageInput{
		TimePeriod: &types.DateInterval{
			Start: aws.String(currentStart.Format("2006-01-02")),
			End:   aws.String(currentEnd.Format("2006-01-02")),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{ceMetric()},
		GroupBy: []types.GroupDefinition{
			{Type: types.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")},
		},
	}
	if ceFilter != nil {
		currentInput.Filter = ceFilter
	}

	currentResult, err := client.GetCostAndUsage(ctx, currentInput)
	if err != nil {
		return nil, fmt.Errorf("failed to get current period cost: %w", err)
	}

	// Get previous period cost (total only)
	prevInput := &costexplorer.GetCostAndUsageInput{
		TimePeriod: &types.DateInterval{
			Start: aws.String(prevStart.Format("2006-01-02")),
			End:   aws.String(prevEnd.Format("2006-01-02")),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{ceMetric()},
	}
	if ceFilter != nil {
		prevInput.Filter = ceFilter
	}

	prevResult, err := client.GetCostAndUsage(ctx, prevInput)
	if err != nil {
		return nil, fmt.Errorf("failed to get previous period cost: %w", err)
	}

	// Process results
	costData := &core.CostData{
		AccountID:           accountID,
		CurrentPeriodStart:  currentStart,
		CurrentPeriodEnd:    currentEnd.AddDate(0, 0, -1), // last day included
		PreviousPeriodStart: prevStart,
		PreviousPeriodEnd:   prevEnd.AddDate(0, 0, -1),
		Currency:            "USD",
		ServiceCosts:        []core.ServiceCost{},
	}

	// Parse current period service costs
	for _, period := range currentResult.ResultsByTime {
		for _, group := range period.Groups {
			if len(group.Keys) > 0 {
				serviceName := group.Keys[0]
				if metric, ok := group.Metrics[ceMetric()]; ok {
					cost, _ := strconv.ParseFloat(aws.ToString(metric.Amount), 64)
					if cost > 0.01 { // Filter out negligible costs
						costData.ServiceCosts = append(costData.ServiceCosts, core.ServiceCost{
							ServiceName: serviceName,
							Cost:        cost,
							Currency:    aws.ToString(metric.Unit),
						})
						costData.CurrentPeriodCost += cost
					}
				}
			}
		}
	}

	// Parse previous period total cost
	for _, period := range prevResult.ResultsByTime {
		if len(period.Total) > 0 {
			if metric, ok := period.Total[ceMetric()]; ok {
				cost, _ := strconv.ParseFloat(aws.ToString(metric.Amount), 64)
				costData.PreviousPeriodCost += cost
			}
		}
	}

	// Calculate percent change
	if costData.PreviousPeriodCost > 0 {
		change := ((costData.CurrentPeriodCost - costData.PreviousPeriodCost) / costData.PreviousPeriodCost) * 100
		costData.PercentChange = &change
	}

	return costData, nil
}

// GetTrend retrieves cost trend data for the specified number of months.
func (p *Provider) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]core.TrendPoint, error) {
	client := costexplorer.NewFromConfig(p.cfg)

	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -months, 0)
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	input := &costexplorer.GetCostAndUsageInput{
		TimePeriod: &types.DateInterval{
			Start: aws.String(start.Format("2006-01-02")),
			End:   aws.String(end.Format("2006-01-02")),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{ceMetric()},
	}

	// Add tag filter if specified
	if len(tags) > 0 {
		var tagFilters []types.Expression
		for k, v := range tags {
			tagFilters = append(tagFilters, types.Expression{
				Tags: &types.TagValues{
					Key:    aws.String(k),
					Values: []string{v},
				},
			})
		}
		if len(tagFilters) == 1 {
			input.Filter = &tagFilters[0]
		} else {
			input.Filter = &types.Expression{And: tagFilters}
		}
	}

	result, err := client.GetCostAndUsage(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("failed to get cost trend: %w", err)
	}

	var trend []core.TrendPoint
	for _, period := range result.ResultsByTime {
		cost := 0.0
		if len(period.Total) > 0 {
			if metric, ok := period.Total[ceMetric()]; ok {
				cost, _ = strconv.ParseFloat(aws.ToString(metric.Amount), 64)
			}
		}
		trend = append(trend, core.TrendPoint{
			Period: aws.ToString(period.TimePeriod.Start)[:7], // "2024-01" format
			Cost:   cost,
		})
	}

	return trend, nil
}

// sortServiceCostsByValue sorts service costs by cost descending.
func sortServiceCostsByValue(costs []core.ServiceCost) []core.ServiceCost {
	// Simple bubble sort (could use sort.Slice for larger datasets)
	for i := 0; i < len(costs); i++ {
		for j := i + 1; j < len(costs); j++ {
			if costs[j].Cost > costs[i].Cost {
				costs[i], costs[j] = costs[j], costs[i]
			}
		}
	}
	return costs
}
