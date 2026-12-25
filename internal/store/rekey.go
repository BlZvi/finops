package store

import (
	"context"
	"fmt"

	"github.com/BlZvi/finops-dashboard/internal/secrets"
)

// RekeyAll re-encrypts every sealed secret (connections and notification channels) from oldKey
// to newKey in a single transaction. If any value cannot be opened with oldKey nothing changes.
// Returns the number of values re-encrypted.
func (s *Store) RekeyAll(ctx context.Context, oldKey, newKey string) (int, error) {
	rk, err := secrets.NewRekeyer(oldKey, newKey)
	if err != nil {
		return 0, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n := 0
	for _, t := range []struct{ table, label string }{{"connections", "connection"}, {"notification_channels", "channel"}} {
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT id, name, secret FROM %s WHERE secret IS NOT NULL FOR UPDATE`, t.table))
		if err != nil {
			return 0, err
		}
		type item struct{ id, name, sealed string }
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.name, &it.sealed); err != nil {
				rows.Close()
				return 0, err
			}
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, it := range items {
			re, err := rk.Rekey(it.sealed)
			if err != nil {
				return 0, fmt.Errorf("%s %s: %w", t.label, it.name, err)
			}
			if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET secret=$1 WHERE id=$2`, t.table), re, it.id); err != nil {
				return 0, err
			}
			n++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}
