//go:build integration

package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

type panel struct {
	Title   string
	Targets []struct{ RawSQL string }
}

func dashboards(t *testing.T) map[string][]panel {
	files, _ := filepath.Glob("../../deploy/grafana/dashboards/*.json")
	if len(files) == 0 {
		t.Fatal("no dashboards")
	}
	out := map[string][]panel{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct{ Panels []panel }
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(f, err)
		}
		out[filepath.Base(f)] = d.Panels
	}
	return out
}

var timeFilter = regexp.MustCompile(`\$__timeFilter\((\w+)\)`)

// expand fills the variables the way Grafana does with everything of one test account selected.
func expand(q, account string) string {
	q = timeFilter.ReplaceAllString(q, "$1 BETWEEN now() - interval '30 days' AND now()")
	return strings.NewReplacer("${cloud:singlequote}", "'aws'", "${account:singlequote}", "'"+account+"'",
		"${service:singlequote}", "'EC2','S3'", "${region:singlequote}", "'us-east-1'", "${tag_value:singlequote}", "''",
		"$tag_key", "none", "$group_by", "Team", "$granularity", "day", "$__timeFrom()", "(now() - interval '30 days')", "$__timeTo()", "now()").Replace(q)
}

// asGrafana runs one panel query as the read-only role Grafana logs in with.
func asGrafana(t *testing.T, st *Store, q string) [][]any {
	t.Helper()
	ctx := context.Background()
	tx, err := st.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE finops_grafana`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, q, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer rows.Close()
	var out [][]any
	for rows.Next() {
		v, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	return out
}

func panelSQL(t *testing.T, ps []panel, title string) string {
	t.Helper()
	for _, p := range ps {
		if strings.HasPrefix(p.Title, title) {
			return p.Targets[0].RawSQL
		}
	}
	t.Fatalf("no panel %q", title)
	return ""
}

func TestEveryDashboardQueryRuns(t *testing.T) {
	st := openTest(t)
	for file, ps := range dashboards(t) {
		for _, p := range ps {
			for _, target := range p.Targets {
				if target.RawSQL != "" {
					t.Run(file+"/"+p.Title, func(t *testing.T) { asGrafana(t, st, expand(target.RawSQL, "it-none")) })
				}
			}
		}
	}
}

// Today is partial. It must not lower the forecast or the month-over-month change.
func TestForecastIgnoresToday(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const id = "it-forecast"
	defer func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id=$1`, id) }()
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	month := today.AddDate(0, 0, 1-today.Day())
	first := month.AddDate(0, -1, 0)
	var rows []core.CostRow
	for d := first; !d.After(today); d = d.AddDate(0, 0, 1) {
		cost := 10.0
		if d.Equal(today) {
			cost = 0.5
		}
		rows = append(rows, core.CostRow{Day: d, Service: "EC2", Region: "us-east-1", Cost: cost, Currency: "USD"})
	}
	if err := st.ReplaceCosts(ctx, "aws", id, first, rows, true); err != nil {
		t.Fatal(err)
	}
	days := month.AddDate(0, 1, -1).Day()
	for file, ps := range dashboards(t) {
		if !strings.Contains(file, "finops-a") && !strings.Contains(file, "finops-cloud") {
			continue
		}
		for title, want := range map[string]float64{"Forecast": float64(10 * days), "MoM": 0} {
			got := asGrafana(t, st, "SELECT x::float8 FROM ("+expand(panelSQL(t, ps, title), id)+") AS q(x)")
			if today.Day() == 1 { // no complete day yet
				if got[0][0] != nil {
					t.Errorf("%s %s: %v on the first, want no data", file, title, got[0][0])
				}
			} else if v, _ := got[0][0].(float64); got[0][0] == nil || v != want {
				t.Errorf("%s %s = %v, want %v", file, title, got[0][0], want)
			}
		}
	}
}

func TestTopMoversCompareCompleteWeeks(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const id = "it-movers"
	defer func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id=$1`, id) }()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	var rows []core.CostRow
	for i := range 15 { // today counts back to 14 days ago
		ec2, s3 := 10.0, 5.0
		if i <= 7 {
			ec2 = 30
		}
		if i == 0 {
			ec2, s3 = 1000, 1000 // partial day: must be ignored
		}
		d := today.AddDate(0, 0, -i)
		rows = append(rows, core.CostRow{Day: d, Service: "EC2", Region: "us-east-1", Cost: ec2, Currency: "USD"},
			core.CostRow{Day: d, Service: "S3", Region: "us-east-1", Cost: s3, Currency: "USD"})
	}
	if err := st.ReplaceCosts(ctx, "aws", id, today.AddDate(0, 0, -20), rows, true); err != nil {
		t.Fatal(err)
	}
	got := asGrafana(t, st, `SELECT service, "last 7 days"::float8, "7 days before"::float8, change::float8, "change %"::float8 FROM (`+
		expand(panelSQL(t, dashboards(t)["finops-all.json"], "Top movers"), id)+`) q`)
	if len(got) != 1 || got[0][0] != "EC2" || got[0][1] != 210.0 || got[0][2] != 70.0 || got[0][3] != 140.0 || got[0][4] != 200.0 {
		t.Fatalf("%v", got)
	}
}

func TestBudgetRunOutDate(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const id = "it-burn"
	defer func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM budgets_snapshot WHERE account_id=$1`, id) }()
	if time.Now().UTC().Day() < 4 {
		t.Skip("needs two days of this month")
	}
	for _, b := range []struct {
		name           string
		limit, was, is float64
	}{{"slow", 1000, 10, 30}, {"over", 100, 90, 120}, {"reset", 100, 95, 5}} {
		if _, err := st.Pool.Exec(ctx, `INSERT INTO budgets_snapshot (cloud,account_id,name,limit_amount,actual,captured_at) VALUES
			('aws',$1,$2,$3,$4,now()-interval '2 days'),('aws',$1,$2,$3,$5,now())`, id, b.name, b.limit, b.was, b.is); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string][]any{}
	for _, r := range asGrafana(t, st, `SELECT budget, "per day"::float8, "runs out"-now()::date, status FROM (`+
		expand(panelSQL(t, dashboards(t)["finops-all.json"], "Budget burn-down"), id)+`) q`) {
		got[r[0].(string)] = r[1:]
	}
	if r := got["slow"]; r == nil || r[0] != 10.0 || r[1] != int32(97) || r[2] != "later" {
		t.Errorf("slow: %v", r)
	}
	if r := got["over"]; r == nil || r[1] != nil || r[2] != "exceeded" {
		t.Errorf("over: %v", r)
	}
	if r := got["reset"]; r == nil || r[1] != nil || r[2] != "not enough data" {
		t.Errorf("reset: %v", r)
	}
}
