package pilot

import (
	"context"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

type SourceStatus struct {
	Target
	Billing         string     `json:"billingStatus"`
	LastSync        *time.Time `json:"lastBillingSync,omitempty"`
	LastDay         *string    `json:"lastBillingDay,omitempty"`
	InventoryStatus string     `json:"inventoryStatus"`
	Resources       int        `json:"resources"`
	Unpriced        int        `json:"unpriced"`
}

type Status struct {
	Ready       bool           `json:"ready"`
	InventoryAt *time.Time     `json:"inventoryAt,omitempty"`
	Sources     []SourceStatus `json:"sources"`
}

// Readiness requires a successful, recent sync with an observed allocation
// row, including zero or credit amounts. A quiet account needs manual review.
func (p *Plan) Readiness(ctx context.Context, st *store.Store, now time.Time, stale time.Duration) (Status, error) {
	rows, err := st.Pool.Query(ctx, `SELECT c.name,c.cloud,COALESCE(a.account_id,''),a.last_synced_at,
  COALESCE((SELECT status FROM sync_runs WHERE connection_id=c.id ORDER BY started_at DESC LIMIT 1),'pending'),
  (SELECT to_char(MAX(day),'YYYY-MM-DD') FROM cost_daily
   WHERE cloud=a.cloud AND account_id=a.account_id AND usage_type='allocation'
    AND day >= $2::date-7 AND day < $2::date)
 FROM connections c LEFT JOIN accounts a ON a.connection_id=c.id AND a.cloud=c.cloud
 WHERE c.worker=$1 AND c.mode='read' AND c.enabled AND c.spec->>'managed'='allocation'`, p.Worker, now.UTC().Format(time.DateOnly))
	if err != nil {
		return Status{}, err
	}
	defer rows.Close()
	type key struct{ name, cloud, id string }
	byTarget := map[key]SourceStatus{}
	for rows.Next() {
		var k key
		var s SourceStatus
		if err := rows.Scan(&k.name, &k.cloud, &k.id, &s.LastSync, &s.Billing, &s.LastDay); err != nil {
			return Status{}, err
		}
		byTarget[k] = s
	}
	if err := rows.Err(); err != nil {
		return Status{}, err
	}
	out := Status{Ready: len(p.Targets) > 0}
	p.mu.RLock()
	defer p.mu.RUnlock()
	counts := map[[2]string][2]int{}
	if n := len(p.history); n > 0 {
		latest := p.history[n-1]
		out.InventoryAt = &latest.AsOf
		for _, r := range latest.Resources {
			k := [2]string{r.Cloud, r.Account}
			v := counts[k]
			v[0]++
			if r.Hourly == nil {
				v[1]++
			}
			counts[k] = v
		}
	}
	for _, t := range p.Targets {
		s, ok := byTarget[key{t.Name, t.Cloud, t.Account}]
		if !ok {
			// A failure opening the reader can occur before its first account is registered.
			if first := byTarget[key{t.Name, t.Cloud, ""}]; first.Billing == "error" || first.Billing == "partial" {
				s, ok = first, true
			}
		}
		s.Target = t
		switch {
		case !ok:
			s.Billing = "pending"
		case s.Billing != "ok":
		case s.LastSync == nil || s.LastSync.After(now.Add(time.Minute)) || now.Sub(*s.LastSync) > stale:
			s.Billing = "stale"
		case s.LastDay == nil:
			s.Billing = "empty"
		}
		if s.Billing != "ok" {
			out.Ready = false
		}
		s.InventoryStatus = "disabled"
		if t.Inventory {
			v := counts[[2]string{t.Cloud, t.Account}]
			s.Resources, s.Unpriced = v[0], v[1]
			switch {
			case p.failures[t.Name]:
				s.InventoryStatus = "error"
			case out.InventoryAt == nil:
				s.InventoryStatus = "pending"
			case now.Sub(*out.InventoryAt) > stale || out.InventoryAt.After(now.Add(time.Minute)):
				s.InventoryStatus = "stale"
			default:
				s.InventoryStatus = "ok"
			}
			if s.InventoryStatus != "ok" {
				out.Ready = false
			}
		}
		out.Sources = append(out.Sources, s)
	}
	return out, nil
}
