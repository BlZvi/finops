package store

import (
	"context"
	"fmt"
)

// ApplyAllocations reconciles only the allocation specs previously managed by
// this worker. A name owned by any other source aborts the entire update.
func (s *Store) ApplyAllocations(ctx context.Context, worker string, conns []Connection) error {
	if worker == "" || len(conns) == 0 {
		return fmt.Errorf("managed allocations require a named worker and connections")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('finops:managed:' || $1, 0))`, worker); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE connections SET enabled=false WHERE worker=$1 AND mode='read' AND spec->>'managed'='allocation'`, worker); err != nil {
		return err
	}
	for _, c := range conns {
		if c.Worker != worker || c.Mode != "read" || c.Secret != "" || c.Discover {
			return fmt.Errorf("invalid managed connection %q", c.Name)
		}
		result, err := tx.Exec(ctx, `
            INSERT INTO connections (id,cloud,name,method,mode,spec,worker)
            VALUES ($1,$2,$3,$4,'read',$5::jsonb || '{"managed":"allocation"}'::jsonb,$6)
            ON CONFLICT (name) DO UPDATE SET method=excluded.method,spec=excluded.spec,enabled=true
            WHERE connections.mode='read' AND connections.cloud=excluded.cloud AND connections.worker=$6
              AND connections.spec->>'managed'='allocation'`, c.ID, c.Cloud, c.Name, c.Method, c.Spec, worker)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fmt.Errorf("connection %q is already owned by another source", c.Name)
		}
	}
	return tx.Commit(ctx)
}
