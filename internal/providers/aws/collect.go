package aws

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// CollectDaily implements core.CostCollector using Cost Explorer.
// from/to are inclusive days. One SERVICE+REGION pass plus one SERVICE+TAG pass per tag key.
func (p *Provider) CollectDaily(ctx context.Context, accountID string, from, to time.Time) ([]core.CostRow, error) {
	return p.CollectDailyTags(ctx, accountID, from, to, true)
}

// CollectDailyTags implements core.TagGatedCollector. Each Cost Explorer request is billed, and the
// tag passes are one request per key, so callers skip them (withTags=false) on most scheduled runs.
func (p *Provider) CollectDailyTags(ctx context.Context, accountID string, from, to time.Time, withTags bool) ([]core.CostRow, error) {
	client := costexplorer.NewFromConfig(p.cfg)
	period := &types.DateInterval{
		Start: aws.String(from.Format("2006-01-02")),
		End:   aws.String(to.AddDate(0, 0, 1).Format("2006-01-02")), // CE end is exclusive
	}
	// In a member account CE is scoped to itself; in a payer account, filter to the requested linked account.
	acctFilter := &types.Expression{Dimensions: &types.DimensionValues{
		Key: types.DimensionLinkedAccount, Values: []string{accountID}}}

	var rows []core.CostRow
	run := func(second types.GroupDefinition, tagKey string) error {
		in := &costexplorer.GetCostAndUsageInput{
			TimePeriod:  period,
			Granularity: types.GranularityDaily,
			Metrics:     []string{ceMetric()},
			Filter:      acctFilter,
			GroupBy: []types.GroupDefinition{
				{Type: types.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")},
				second,
			},
		}
		for {
			if err := beforeCE(ctx); err != nil {
				return err
			}
			out, err := client.GetCostAndUsage(ctx, in)
			if err != nil {
				return err
			}
			for _, r := range out.ResultsByTime {
				day, err := time.Parse("2006-01-02", aws.ToString(r.TimePeriod.Start))
				if err != nil {
					return err
				}
				for _, g := range r.Groups {
					if len(g.Keys) < 2 {
						continue
					}
					m := g.Metrics[ceMetric()]
					cost, _ := strconv.ParseFloat(aws.ToString(m.Amount), 64)
					row := core.CostRow{Day: day, Service: g.Keys[0], Cost: cost, Currency: aws.ToString(m.Unit)}
					if tagKey == "" {
						row.Region = g.Keys[1]
					} else {
						// CE returns tag groups as "key$value"
						val := strings.TrimPrefix(g.Keys[1], tagKey+"$")
						row.UsageType = "tag:" + tagKey
						row.Tags = map[string]string{tagKey: val}
					}
					rows = append(rows, row)
				}
			}
			if out.NextPageToken == nil {
				return nil
			}
			in.NextPageToken = out.NextPageToken
		}
	}
	if err := run(types.GroupDefinition{Type: types.GroupDefinitionTypeDimension, Key: aws.String("REGION")}, ""); err != nil {
		return nil, fmt.Errorf("cost explorer: %w", err)
	}
	if !withTags {
		return rows, nil
	}
	for _, k := range core.CostTagKeys {
		if err := run(types.GroupDefinition{Type: types.GroupDefinitionTypeTag, Key: aws.String(k)}, k); err != nil {
			return nil, fmt.Errorf("cost explorer tag %s: %w", k, err)
		}
	}
	return rows, nil
}

// GetAnomalies implements core.AnomalyLister via Cost Explorer.
func (p *Provider) GetAnomalies(ctx context.Context, accountID string, from, to time.Time) ([]core.Anomaly, error) {
	client := costexplorer.NewFromConfig(p.cfg)
	in := &costexplorer.GetAnomaliesInput{DateInterval: &types.AnomalyDateInterval{
		StartDate: aws.String(from.Format("2006-01-02")),
		EndDate:   aws.String(to.Format("2006-01-02")),
	}}
	var out []core.Anomaly
	for {
		if err := beforeCE(ctx); err != nil {
			return nil, err
		}
		res, err := client.GetAnomalies(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, a := range res.Anomalies {
			an := core.Anomaly{ID: aws.ToString(a.AnomalyId), Source: "aws"}
			if a.AnomalyStartDate != nil {
				an.StartDay, _ = time.Parse("2006-01-02", (*a.AnomalyStartDate)[:10])
			}
			if a.AnomalyEndDate != nil {
				an.EndDay, _ = time.Parse("2006-01-02", (*a.AnomalyEndDate)[:10])
			}
			if a.Impact != nil {
				an.Impact = a.Impact.TotalImpact
			}
			if len(a.RootCauses) > 0 {
				an.Service = aws.ToString(a.RootCauses[0].Service)
			}
			if accountID != "" && len(a.RootCauses) > 0 {
				match := false
				for _, rc := range a.RootCauses {
					if aws.ToString(rc.LinkedAccount) == accountID || aws.ToString(rc.LinkedAccount) == "" {
						match = true
					}
				}
				if !match {
					continue
				}
			}
			out = append(out, an)
		}
		if res.NextPageToken == nil {
			return out, nil
		}
		in.NextPageToken = res.NextPageToken
	}
}
