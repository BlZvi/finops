package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/prices"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

type inventoryReader interface {
	Inventory(context.Context) ([]fleet.Resource, error)
}
type regionalReader interface {
	Inventory(context.Context, string, []string) ([]fleet.Resource, error)
}
type addressReader interface {
	UnusedIPs(context.Context) ([]fleet.Resource, error)
}
type fetchFunc func(context.Context, Target, connect.Spec) ([]fleet.Resource, error)

func fetch(ctx context.Context, t Target, s connect.Spec) ([]fleet.Resource, error) {
	res, err := connect.Build(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	if len(res.Accounts) != 1 || len(res.Warnings) > 0 || res.Accounts[0].ID != t.Account || string(res.Accounts[0].Cloud) != t.Cloud {
		return nil, fmt.Errorf("unexpected account returned by provider")
	}
	provider := res.Providers[t.Account]
	var items []fleet.Resource
	if t.Cloud == "aws" {
		source, ok := provider.(regionalReader)
		if !ok {
			return nil, fmt.Errorf("regional inventory unavailable")
		}
		items, err = source.Inventory(ctx, t.Account, t.Regions)
	} else {
		source, ok := provider.(inventoryReader)
		if !ok {
			return nil, fmt.Errorf("inventory unavailable")
		}
		items, err = source.Inventory(ctx)
	}
	if err != nil {
		return nil, err
	}
	if t.IPs {
		source, ok := provider.(addressReader)
		if !ok {
			return nil, fmt.Errorf("address inventory unavailable")
		}
		ips, err := source.UnusedIPs(ctx)
		if err != nil {
			return nil, err
		}
		items = append(items, ips...)
	}
	return items, nil
}

const (
	maxSnapshots = 120
	// Keep the decoded archive bounded on the single Cloud Run instance.
	maxHistoryBytes = 48 << 20
)

func (p *Plan) collect(ctx context.Context, at time.Time, read fetchFunc) (fleet.Snapshot, map[string]bool, error) {
	all := fleet.Snapshot{AsOf: at, Source: "Scheduled cloud inventory", Resources: []fleet.Resource{}}
	failures := map[string]bool{}
	var problems []error
	for _, t := range p.Targets {
		if !t.Inventory {
			continue
		}
		one, err := p.collectOne(ctx, t, at, read)
		if err != nil {
			failures[t.Name] = true
			problems = append(problems, fmt.Errorf("inventory %s: %w", t.Name, err))
			continue
		}
		all.Resources = append(all.Resources, one...)
	}
	if len(problems) > 0 {
		return fleet.Snapshot{}, failures, errors.Join(problems...)
	}
	if err := all.Prepare(p.rates); err != nil {
		return fleet.Snapshot{}, failures, err
	}
	return all, failures, nil
}

func (p *Plan) collectOne(ctx context.Context, t Target, at time.Time, read fetchFunc) ([]fleet.Resource, error) {
	rc, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	items, err := read(rc, t, p.specs[t.Name])
	if err != nil {
		return nil, err
	}
	for _, r := range items {
		if r.Cloud != t.Cloud || r.Account != t.Account || t.Cloud == "aws" && !slices.Contains(t.Regions, r.Location) {
			return nil, fmt.Errorf("resource outside requested account or region")
		}
	}
	part := fleet.Snapshot{AsOf: at, Source: "Scheduled inventory", Resources: items}
	var rates []fleet.SKU
	if t.Catalog {
		rates, _, err = p.catalogs[t.Name].Rates(rc, part, prices.Options{GoogleAPIKey: os.Getenv("GOOGLE_CLOUD_BILLING_API_KEY")})
		if err != nil {
			return nil, err
		}
	}
	if err := part.Prepare(rates); err != nil {
		return nil, err
	}
	return part.Resources, nil
}

// History is immutable after publication. A new slice replaces the old one
// after commit so in-flight requests can complete against their original data.
func (p *Plan) History() []fleet.Snapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.history
}

// Restore loads only snapshots collected with this exact account and region
// selection. Removing an account also removes it from the visible history.
func (p *Plan) Restore(ctx context.Context, st *store.Store) error {
	if !p.HasInventory() {
		return nil
	}
	rows, err := st.Pool.Query(ctx, `SELECT snapshot FROM inventory_snapshots
   WHERE worker=$1 AND targets=$2::jsonb ORDER BY observed_at DESC LIMIT $3`, p.Worker, p.scope, maxSnapshots)
	if err != nil {
		return err
	}
	defer rows.Close()
	var history []fleet.Snapshot
	total := 0
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return err
		}
		total += len(data)
		if total > maxHistoryBytes && len(history) > 0 {
			break
		}
		var snap fleet.Snapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			return err
		}
		if snap.Demo {
			return fmt.Errorf("demo inventory in managed history")
		}
		if err := snap.Prepare(nil); err != nil {
			return err
		}
		history = append(history, snap)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.Reverse(history)
	p.mu.Lock()
	p.history = history
	p.mu.Unlock()
	return nil
}

// RunInventory runs independently of billing and never replaces an account
// with an empty result when a reader fails. The DB lock also covers rollouts.
func (p *Plan) RunInventory(ctx context.Context, st *store.Store) error {
	return p.runInventory(ctx, st, time.Now().UTC().Truncate(time.Microsecond), fetch)
}

func (p *Plan) runInventory(ctx context.Context, st *store.Store, at time.Time, read fetchFunc) (err error) {
	if !p.HasInventory() {
		return nil
	}
	unlock, ok, err := st.TryLock(ctx, "inventory:"+p.Worker)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	failed := map[string]bool{}
	defer func() {
		if err != nil && len(failed) == 0 {
			for _, t := range p.Targets {
				if t.Inventory {
					failed[t.Name] = true
				}
			}
		}
		p.mu.Lock()
		p.failures = failed
		p.mu.Unlock()
	}()
	snap, failed, err := p.collect(ctx, at, read)
	if err != nil {
		return err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if len(data) > maxHistoryBytes {
		return fmt.Errorf("inventory exceeds the 48 MiB pilot limit")
	}
	tx, err := st.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `INSERT INTO inventory_snapshots(worker,observed_at,targets,snapshot)
 VALUES($1,$2,$3::jsonb,$4::jsonb)`, p.Worker, at, p.scope, data); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM inventory_snapshots WHERE worker=$1 AND observed_at IN (
 SELECT observed_at FROM inventory_snapshots WHERE worker=$1 ORDER BY observed_at DESC OFFSET $2)`, p.Worker, maxSnapshots); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	return p.Restore(ctx, st)
}
