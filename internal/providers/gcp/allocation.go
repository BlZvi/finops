package gcp

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"google.golang.org/api/iterator"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Use scalar subqueries so repeated labels, tags and credits never multiply a
// charge. Resource labels take precedence over Cloud tags and project labels.
func allocationQuery(table string, projects []string, partition string, from, to time.Time, k core.AllocationKeys) (bigquery.QueryConfig, error) {
	if table == "" {
		return bigquery.QueryConfig{}, ErrNoBillingTable
	}
	if !tableRe.MatchString(table) {
		return bigquery.QueryConfig{}, fmt.Errorf("invalid billing_export_table %q", table)
	}
	value := func(param string) string {
		return fmt.Sprintf(`COALESCE(
            (SELECT MAX(l.value) FROM UNNEST(labels) l WHERE l.key=@%[1]s),
            (SELECT IF(COUNT(DISTINCT t.value)=1, MAX(t.value), '') FROM UNNEST(tags) t WHERE t.key=@%[1]s HAVING COUNT(*)>0),
            (SELECT MAX(p.value) FROM UNNEST(project.labels) p WHERE p.key=@%[1]s), '')`, param)
	}
	filter, params := partitionFilter(partition, from)
	return bigquery.QueryConfig{
		Q: "SELECT project.id AS project_id, DATE(usage_start_time) AS day, currency, IFNULL(service.description,'Other') AS service, " +
			value("ownerKey") + " AS owner, " + value("projectKey") + " AS project_tag, " + value("ttlKey") + " AS ttl, " +
			"SUM(cost + IFNULL((SELECT SUM(c.amount) FROM UNNEST(credits) c),0)) AS cost " +
			"FROM `" + table + "` WHERE project.id IN UNNEST(@projects) AND DATE(usage_start_time) BETWEEN @from AND @to" + filter + " GROUP BY 1,2,3,4,5,6,7",
		Parameters: append(append(windowParams(projects, from, to),
			bigquery.QueryParameter{Name: "ownerKey", Value: k.Owner}, bigquery.QueryParameter{Name: "projectKey", Value: k.Project},
			bigquery.QueryParameter{Name: "ttlKey", Value: k.TTL}), params...),
	}, nil
}

func (p *Provider) CollectAllocations(ctx context.Context, account string, from, to time.Time, k core.AllocationKeys) ([]core.CostRow, error) {
	if _, err := allocationQuery(p.billingTable, nil, "", from, to, k); err != nil {
		return nil, err
	}
	key := windowKey("allocation", from, to) + fmt.Sprintf("|%#v", k)
	return p.export.shared(account, key, func(projects []string) (map[string][]core.CostRow, error) {
		return p.queryAllocations(ctx, projects, from, to, k)
	})
}

func (p *Provider) queryAllocations(ctx context.Context, projects []string, from, to time.Time, k core.AllocationKeys) (map[string][]core.CostRow, error) {
	client, err := bigquery.NewClient(ctx, p.jobProject, p.opts...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()
	cfg, err := allocationQuery(p.billingTable, projects, p.partitionColumn(ctx, client), from, to, k)
	if err != nil {
		return nil, err
	}
	it, err := p.read(ctx, client, cfg)
	if err != nil {
		return nil, err
	}
	rows := map[string][]core.CostRow{}
	for {
		var r struct {
			ProjectID                     string `bigquery:"project_id"`
			Day                           civil.Date
			Currency, Service, Owner, TTL string
			Project                       string `bigquery:"project_tag"`
			Cost                          float64
		}
		err := it.Next(&r)
		if err == iterator.Done {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		row := core.AllocationRow(r.Day.In(time.UTC), r.Currency, r.Cost, r.Owner, r.Project, r.TTL)
		row.Service = r.Service
		rows[r.ProjectID] = append(rows[r.ProjectID], row)
	}
}
