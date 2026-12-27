package allocation

import (
	"context"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Load only returns active allocation connections. Never expose provider
// errors, credentials or connection specs to the dashboard.
func Load(ctx context.Context, st *store.Store, worker string, now time.Time) (Report, error) {
	today := Midnight(now)
	rows, err := st.Pool.Query(ctx, `
      WITH recent AS (
        SELECT d.cloud,d.account_id,d.currency,d.tags,d.tags_hash,d.day,d.service,sum(d.cost)::float8 AS amount
        FROM cost_daily d
        JOIN accounts a USING (cloud,account_id)
        JOIN connections c ON c.id=a.connection_id
        WHERE c.enabled AND c.mode='read' AND c.spec->'params'->>'billing_mode'='allocation'
          AND ($1='' OR c.worker=$1)
          AND d.usage_type='allocation' AND d.day >= $2 AND d.day < $3
        GROUP BY d.cloud,d.account_id,d.currency,d.tags,d.tags_hash,d.day,d.service
      )
      SELECT r.cloud,r.account_id,r.currency,r.tags->>'owner',r.tags->>'project',r.tags->>'ttl',
             r.day,r.amount,r.service,
             (SELECT min(d.day) FROM cost_daily d
              WHERE d.usage_type='allocation' AND d.cloud=r.cloud AND d.account_id=r.account_id
                AND d.currency=r.currency AND d.tags_hash=r.tags_hash AND d.tags=r.tags)
      FROM recent r`, worker, today.AddDate(0, 0, -Window), today)
	if err != nil {
		return Report{}, err
	}
	defer rows.Close()
	var charges []Charge
	for rows.Next() {
		var c Charge
		if err := rows.Scan(&c.Cloud, &c.Account, &c.Currency, &c.Owner, &c.Project, &c.TTL, &c.Day, &c.Cost, &c.Service, &c.First); err != nil {
			return Report{}, err
		}
		charges = append(charges, c)
	}
	if err := rows.Err(); err != nil {
		return Report{}, err
	}
	report := Build(now, charges)
	report.Sources, err = Sources(ctx, st, worker, now)
	return report, err
}

// Sources reads connection health independently of the cost query.
func Sources(ctx context.Context, st *store.Store, worker string, now time.Time) ([]Source, error) {
	result := []Source{}
	sources, err := st.Pool.Query(ctx, `
        SELECT c.name,c.cloud,coalesce((SELECT s.status FROM sync_runs s WHERE s.connection_id=c.id
               ORDER BY s.started_at DESC LIMIT 1),'pending'),min(a.last_synced_at)
        FROM connections c LEFT JOIN accounts a ON a.connection_id=c.id
        WHERE c.enabled AND c.mode='read' AND c.spec->'params'->>'billing_mode'='allocation'
          AND ($1='' OR c.worker=$1)
        GROUP BY c.id ORDER BY c.name`, worker)
	if err != nil {
		return nil, err
	}
	defer sources.Close()
	for sources.Next() {
		var s Source
		if err := sources.Scan(&s.Name, &s.Cloud, &s.Status, &s.Updated); err != nil {
			return nil, err
		}
		if s.Status == "ok" && (s.Updated == nil || now.Sub(*s.Updated) > 36*time.Hour) {
			s.Status = "stale"
		}
		result = append(result, s)
	}
	return result, sources.Err()
}
