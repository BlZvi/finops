package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Spend sums the complete days of one currency.
type Spend struct {
	Currency                             string
	Yesterday, Week, PreviousWeek, Month float64
}

// Spends returns the totals of every currency, largest week first. today is midnight UTC.
func (s *Store) Spends(ctx context.Context, today time.Time) ([]Spend, error) {
	rows, err := s.Pool.Query(ctx, `SELECT currency,
		coalesce(sum(cost) FILTER (WHERE day = $1::date - 1), 0)::float8, coalesce(sum(cost) FILTER (WHERE day >= $1::date - 7), 0)::float8,
		coalesce(sum(cost) FILTER (WHERE day >= $1::date - 14 AND day < $1::date - 7), 0)::float8,
		coalesce(sum(cost) FILTER (WHERE day >= date_trunc('month', $1::date)::date), 0)::float8
		FROM cost_daily WHERE usage_type NOT LIKE 'tag:%' AND day < $1::date
		AND day >= least($1::date - 14, date_trunc('month', $1::date)::date)
		GROUP BY 1 ORDER BY 3 DESC`, today)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Spend])
}

// Mover is a service or workload whose cost changed between the last two 7-day periods.
type Mover struct {
	Cloud, AccountID, Name, Currency string
	Week, PreviousWeek               float64
}

// Movers returns the largest changes, up or down, of at least 1 currency unit.
func (s *Store) Movers(ctx context.Context, today time.Time, limit int) ([]Mover, error) {
	rows, err := s.Pool.Query(ctx, `SELECT * FROM (SELECT cloud, account_id, `+workload+` AS name, currency,
		coalesce(sum(cost) FILTER (WHERE day >= $1::date - 7), 0)::float8 AS week,
		coalesce(sum(cost) FILTER (WHERE day < $1::date - 7), 0)::float8 AS previous
		FROM cost_daily WHERE usage_type NOT LIKE 'tag:%' AND day >= $1::date - 14 AND day < $1::date GROUP BY 1,2,3,4) w
		WHERE abs(week - previous) >= 1 ORDER BY abs(week - previous) DESC, name LIMIT $2`, today, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Mover])
}

// StoredAnomaly is an anomaly with its account.
type StoredAnomaly struct {
	core.Anomaly
	Cloud, AccountID string
	Detected         time.Time
}

// RecentAnomalies returns those that started or were detected since then, largest first.
func (s *Store) RecentAnomalies(ctx context.Context, since time.Time) ([]StoredAnomaly, error) {
	rows, err := s.Pool.Query(ctx, `SELECT cloud, account_id, service, start_day, coalesce(impact,0)::float8, source, detected_at
		FROM anomalies WHERE start_day >= $1::date OR detected_at >= $1 ORDER BY impact DESC NULLS LAST, id LIMIT 100`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (StoredAnomaly, error) {
		var a StoredAnomaly
		var start *time.Time
		err := r.Scan(&a.Cloud, &a.AccountID, &a.Service, &start, &a.Impact, &a.Source, &a.Detected)
		if start != nil {
			a.StartDay = *start
		}
		return a, err
	})
}

// BudgetBurn is a budget that is used up or will be before the month ends.
type BudgetBurn struct {
	Cloud, AccountID, Name, Status string
	OutOn                          *time.Time
	Actual, Limit                  float64
	Currency                       string
}

// BudgetsAtRisk lists budgets that are exceeded or run out this month.
func (s *Store) BudgetsAtRisk(ctx context.Context) ([]BudgetBurn, error) {
	rows, err := s.Pool.Query(ctx, `SELECT cloud, account_id, name, status, out_on, actual::float8, limit_amount::float8, currency
		FROM budget_burn WHERE status IN ('exceeded','this month') ORDER BY out_on NULLS FIRST, name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[BudgetBurn])
}
