package allocation

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Period includes a comparison window of the same number of days or calendar
// months. Until is exclusive, just like the daily billing query.
type Period struct {
	Previous, From, Until time.Time
	Monthly               bool
}

func HistoryPeriod(now time.Time, span, through string) (Period, error) {
	until := Midnight(now)
	if through != "" {
		end, err := time.Parse(time.DateOnly, through)
		if err != nil || end.Year() < 3 || !end.Before(until) {
			return Period{}, fmt.Errorf("choose a completed UTC day")
		}
		until = end.AddDate(0, 0, 1)
	}
	if span == "12mo" {
		until = time.Date(until.Year(), until.Month(), 1, 0, 0, 0, 0, time.UTC)
		return Period{until.AddDate(-2, 0, 0), until.AddDate(-1, 0, 0), until, true}, nil
	}
	days := map[string]int{"": 30, "7d": 7, "30d": 30, "90d": 90}[span]
	if days == 0 {
		return Period{}, fmt.Errorf("select 7d, 30d, 90d or 12mo")
	}
	return Period{until.AddDate(0, 0, -2*days), until.AddDate(0, 0, -days), until, false}, nil
}

type Dimensions struct {
	Cloud    string `json:"cloud"`
	Account  string `json:"account"`
	Currency string `json:"currency"`
	Owner    string `json:"owner"`
	Project  string `json:"project"`
	Service  string `json:"service"`
}

type Series struct {
	Dimensions
	// A recorded zero is meaningful. Never fill missing days with zeros.
	Daily map[string]float64 `json:"daily"`
}

type History struct {
	Previous string   `json:"previous"`
	From     string   `json:"from"`
	Through  string   `json:"through"`
	Monthly  bool     `json:"monthly"`
	Demo     bool     `json:"demo"`
	CSV      bool     `json:"csv,omitempty"`
	Lines    []Series `json:"lines"`
	Sources  []Source `json:"sources"`
}

type dailyTotals map[Dimensions]map[string]float64

func (m dailyTotals) add(key Dimensions, d time.Time, amount float64) {
	if m[key] == nil {
		m[key] = make(map[string]float64)
	}
	m[key][d.Format(time.DateOnly)] += amount
}

func (m dailyTotals) history(p Period) History {
	h := History{Previous: p.Previous.Format(time.DateOnly), From: p.From.Format(time.DateOnly), Through: p.Until.AddDate(0, 0, -1).Format(time.DateOnly), Monthly: p.Monthly, Lines: make([]Series, 0, len(m)), Sources: []Source{}}
	for key, days := range m {
		h.Lines = append(h.Lines, Series{key, days})
	}
	slices.SortFunc(h.Lines, func(a, b Series) int {
		// Stable ordering also makes currency and filter choices predictable.
		return slices.Compare([]string{a.Currency, a.Cloud, a.Account, a.Project, a.Owner, a.Service}, []string{b.Currency, b.Cloud, b.Account, b.Project, b.Owner, b.Service})
	})
	return h
}

func BuildHistory(p Period, charges []Charge) History {
	totals := dailyTotals{}
	for _, c := range charges {
		if c.Day.Before(p.Previous) || !c.Day.Before(p.Until) {
			continue
		}
		totals.add(Dimensions{c.Cloud, c.Account, c.Currency, c.Owner, c.Project, c.Service}, c.Day, c.Cost)
	}
	return totals.history(p)
}

// LoadHistory includes groups with no recent activity. Never use the seven-day
// report to infer their history. Use the same read-connection scope as Load.
func LoadHistory(ctx context.Context, st *store.Store, worker string, now time.Time, p Period) (History, error) {
	rows, err := st.Pool.Query(ctx, `
        SELECT d.cloud,d.account_id,d.currency,coalesce(d.tags->>'owner',''),
               coalesce(d.tags->>'project',''),d.service,d.day,sum(d.cost)::float8
        FROM cost_daily d
        JOIN accounts a USING (cloud,account_id)
        JOIN connections c ON c.id=a.connection_id
        WHERE c.enabled AND c.mode='read' AND c.spec->'params'->>'billing_mode'='allocation'
          AND ($1='' OR c.worker=$1)
          AND d.usage_type='allocation' AND d.day >= $2 AND d.day < $3
        GROUP BY 1,2,3,4,5,6,7`, worker, p.Previous, p.Until)
	if err != nil {
		return History{}, err
	}
	defer rows.Close()
	totals := dailyTotals{}
	for rows.Next() {
		var key Dimensions
		var d time.Time
		var amount float64
		if err := rows.Scan(&key.Cloud, &key.Account, &key.Currency, &key.Owner, &key.Project, &key.Service, &d, &amount); err != nil {
			return History{}, err
		}
		totals.add(key, d, amount)
	}
	if err := rows.Err(); err != nil {
		return History{}, err
	}
	h := totals.history(p)
	h.Sources, err = Sources(ctx, st, worker, now)
	return h, err
}
