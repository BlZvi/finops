package aws

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/BlZvi/finops-dashboard/internal/commitments"
)

// CommitmentCoverage is an explicit, billed query, independent of allocation
// collection. Both filters apply even when the caller is the management account.
func (p *Provider) CommitmentCoverage(ctx context.Context, account string, from, until time.Time, service string) ([]commitments.Line, error) {
	switch service {
	case "Amazon Elastic Compute Cloud - Compute", "Amazon Relational Database Service", "Amazon ElastiCache",
		"Amazon MemoryDB", "Amazon Redshift", "Amazon Elasticsearch Service", "Amazon OpenSearch Service":
	default:
		return nil, fmt.Errorf("unsupported reservation service %q", service)
	}
	accounts, err := p.GetAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if account == "" || len(accounts) != 1 || accounts[0].ID != account {
		return nil, fmt.Errorf("expected AWS account does not match STS identity")
	}
	client := costexplorer.NewFromConfig(p.cfg)
	period := &types.DateInterval{Start: aws.String(from.Format(time.DateOnly)), End: aws.String(until.Format(time.DateOnly))}
	scope := types.Expression{Dimensions: &types.DimensionValues{Key: types.DimensionLinkedAccount, Values: []string{account}}}
	plans := costexplorer.GetSavingsPlansCoverageInput{Filter: &scope, TimePeriod: period, Granularity: types.GranularityDaily, Metrics: []string{"SpendCoveredBySavingsPlans"}}
	reservations := costexplorer.GetReservationCoverageInput{
		Filter:     &types.Expression{And: []types.Expression{scope, {Dimensions: &types.DimensionValues{Key: types.DimensionService, Values: []string{service}}}}},
		TimePeriod: period, Granularity: types.GranularityDaily, Metrics: []string{"Hour"},
	}
	lines := []commitments.Line{
		{Cloud: "aws", Account: account, Kind: "Savings Plans", Service: "Eligible services", Currency: "USD", Unit: "USD"},
		{Cloud: "aws", Account: account, Kind: "Reservations", Service: service, Unit: "hours"},
	}
	for i := range lines {
		seen := map[time.Time]bool{}
		complete := true
		var covered, eligible float64
		add := func(period *types.DateInterval, amount, total *string) error {
			if period == nil {
				return fmt.Errorf("AWS coverage missing day")
			}
			d, err := time.Parse(time.DateOnly, aws.ToString(period.Start))
			if err != nil || d.Before(from) || !d.Before(until) || seen[d] || d.AddDate(0, 0, 1).Format(time.DateOnly) != aws.ToString(period.End) {
				return fmt.Errorf("AWS coverage invalid or repeated day")
			}
			seen[d] = true
			if amount == nil || total == nil {
				complete = false
				return nil
			}
			a, ea := strconv.ParseFloat(*amount, 64)
			t, et := strconv.ParseFloat(*total, 64)
			if ea != nil || et != nil || math.IsNaN(a) || math.IsNaN(t) || math.IsInf(t, 0) || a < 0 || t < a {
				return fmt.Errorf("invalid AWS coverage amount")
			}
			covered += a
			eligible += t
			return nil
		}
		tokens := map[string]bool{}
		for {
			if err := beforeCE(ctx); err != nil {
				return nil, err
			}
			var next *string
			if i == 0 {
				page, err := client.GetSavingsPlansCoverage(ctx, &plans)
				if err != nil {
					return nil, fmt.Errorf("read Savings Plans coverage: %w", err)
				}
				next = page.NextToken
				for _, item := range page.SavingsPlansCoverages {
					if item.Coverage == nil {
						complete = false
						continue
					}
					if err := add(item.TimePeriod, item.Coverage.SpendCoveredBySavingsPlans, item.Coverage.TotalCost); err != nil {
						return nil, err
					}
				}
				plans.NextToken = next
			} else {
				page, err := client.GetReservationCoverage(ctx, &reservations)
				if err != nil {
					return nil, fmt.Errorf("reservation coverage: %w", err)
				}
				next = page.NextPageToken
				// Total can be repeated across pages. Count each daily observation once.
				for _, item := range page.CoveragesByTime {
					if item.Total == nil || item.Total.CoverageHours == nil {
						complete = false
						continue
					}
					h := item.Total.CoverageHours
					if err := add(item.TimePeriod, h.ReservedHours, h.TotalRunningHours); err != nil {
						return nil, err
					}
				}
				reservations.NextPageToken = next
			}
			if aws.ToString(next) == "" {
				break
			}
			if tokens[*next] || len(tokens)+1 >= int(until.Sub(from)/(24*time.Hour)) {
				return nil, fmt.Errorf("AWS coverage pagination did not advance")
			}
			tokens[*next] = true
		}
		if complete && len(seen) == int(until.Sub(from)/(24*time.Hour)) {
			if err := lines[i].Measure(covered, eligible); err != nil {
				return nil, err
			}
		}
	}
	return lines, nil
}
