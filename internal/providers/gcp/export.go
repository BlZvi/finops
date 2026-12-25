package gcp

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Export is one billing export table read by several projects. BigQuery bills by bytes scanned,
// not by rows returned, so the first project to ask runs one query for all of them and the
// others reuse the result. It lives as long as the providers of one connection build.
type Export struct {
	MaxBytesBilled int64 // a query that would scan more fails without being billed; 0 = no limit

	mu        sync.Mutex
	projects  []string
	partition *string // partition column that is safe to filter on; "" = none
	results   map[string]exportResult
}

type exportResult struct {
	rows map[string][]core.CostRow // by project
	err  error
}

// ShareExport makes p answer from e. Call it before the first collection.
func (p *Provider) ShareExport(e *Export) {
	e.projects = append(e.projects, p.projectID)
	p.export = e
}

// shared returns project's rows of the query identified by key, running it on first use.
func (e *Export) shared(project, key string, run func(projects []string) (map[string][]core.CostRow, error)) ([]core.CostRow, error) {
	e.mu.Lock() // held while the query runs: the other projects wait for its result
	defer e.mu.Unlock()
	projects := e.projects
	if !slices.Contains(projects, project) {
		projects, key = []string{project}, key+"|"+project
	}
	res, ok := e.results[key]
	if !ok {
		res.rows, res.err = run(projects)
		if e.results == nil {
			e.results = map[string]exportResult{}
		}
		e.results[key] = res
	}
	return res.rows[project], res.err
}

func windowKey(kind string, from, to time.Time) string {
	return kind + "|" + from.Format(time.DateOnly) + "|" + to.Format(time.DateOnly)
}

// partitionColumn looks up how the table is partitioned. Only columns that can never be earlier
// than the usage itself qualify; anything else (a view, a custom copy) is read unfiltered.
func (p *Provider) partitionColumn(ctx context.Context, client *bigquery.Client) string {
	if p.export.partition != nil {
		return *p.export.partition
	}
	col := ""
	parts := strings.Split(p.billingTable, ".")
	if n := len(parts); n >= 2 {
		project := strings.Join(parts[:n-2], ".") // may itself contain dots (example.com:project)
		if project == "" {
			project = p.jobProject
		}
		md, err := client.DatasetInProject(project, parts[n-2]).Table(parts[n-1]).Metadata(ctx)
		if err != nil {
			log.Printf("gcp: cannot read partitioning of the billing export, scanning all of it: %v", err)
		} else if md.TimePartitioning != nil {
			switch md.TimePartitioning.Field {
			case "":
				col = "_PARTITIONTIME"
			case "export_time", "usage_start_time":
				col = md.TimePartitioning.Field
			}
		}
	}
	p.export.partition = &col
	return col
}

// partitionFilter limits the scan to partitions that can hold usage since from. There is no
// upper bound, because corrections to a day are exported days later.
func partitionFilter(column string, from time.Time) (string, []bigquery.QueryParameter) {
	if column == "" {
		return "", nil
	}
	return " AND " + column + " >= @partition", []bigquery.QueryParameter{{Name: "partition", Value: from.AddDate(0, 0, -1)}}
}

func windowParams(projects []string, from, to time.Time) []bigquery.QueryParameter {
	return []bigquery.QueryParameter{{Name: "projects", Value: projects},
		{Name: "from", Value: civil.DateOf(from)}, {Name: "to", Value: civil.DateOf(to)}}
}

func (p *Provider) read(ctx context.Context, client *bigquery.Client, cfg bigquery.QueryConfig) (*bigquery.RowIterator, error) {
	q := client.Query(cfg.Q)
	q.Parameters = cfg.Parameters
	q.MaxBytesBilled = p.export.MaxBytesBilled
	it, err := q.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("bigquery: %w", err)
	}
	return it, nil
}
