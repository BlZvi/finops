package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Saving is a stored finding with its history.
type Saving struct {
	core.Finding
	ID                  int64
	Cloud, AccountID    string
	Status              string // open | resolved | dismissed
	Reason              string // why it was dismissed
	FirstSeen, LastSeen time.Time
}

// SaveFindings records what an audit of one account found. Earlier findings that are missing now
// are resolved, but only where checked says the audit really looked.
func (s *Store) SaveFindings(ctx context.Context, cloud, account string, fs []core.Finding, checked func(kind, region string) bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	batch := &pgx.Batch{}
	for _, f := range fs {
		batch.Queue(`INSERT INTO savings_findings (cloud,account_id,kind,region,resource_id,name,owner,detail,monthly_saving,confidence)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (cloud,account_id,kind,region,resource_id) DO UPDATE
			SET name=$6, owner=$7, detail=$8, monthly_saving=$9, confidence=$10, last_seen=now(), resolved_at=NULL`,
			cloud, account, f.Kind, f.Region, f.ResourceID, f.Name, f.Owner, f.Detail, f.MonthlySaving, f.Confidence)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	// now() is fixed for the transaction, so everything saved above has last_seen = now().
	rows, err := tx.Query(ctx, `SELECT id, kind, region FROM savings_findings
		WHERE cloud=$1 AND account_id=$2 AND resolved_at IS NULL AND last_seen < now()`, cloud, account)
	if err != nil {
		return err
	}
	var gone []int64
	var id int64
	var kind, region string
	if _, err := pgx.ForEachRow(rows, []any{&id, &kind, &region}, func() error {
		if checked(kind, region) {
			gone = append(gone, id)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE savings_findings SET resolved_at=now() WHERE id = ANY($1)`, gone); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListSavings lists open findings, or all of them, largest saving first.
func (s *Store) ListSavings(ctx context.Context, all bool) ([]Saving, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,cloud,account_id,kind,region,resource_id,name,owner,detail,monthly_saving::float8,
		confidence,status,dismiss_reason,first_seen,last_seen FROM savings_findings WHERE $1 OR status='open'
		ORDER BY confidence, monthly_saving DESC NULLS LAST, id`, all)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Saving, error) {
		var v Saving
		err := r.Scan(&v.ID, &v.Cloud, &v.AccountID, &v.Kind, &v.Region, &v.ResourceID, &v.Name, &v.Owner, &v.Detail, &v.MonthlySaving,
			&v.Confidence, &v.Status, &v.Reason, &v.FirstSeen, &v.LastSeen)
		return v, err
	})
}

// DismissSaving hides a finding from the backlog, also when later audits see it again.
func (s *Store) DismissSaving(ctx context.Context, id int64, reason string) error {
	return s.setDismissed(ctx, `UPDATE savings_findings SET dismissed_at=now(), dismiss_reason=$2 WHERE id=$1`, id, reason)
}

// ReopenSaving undoes DismissSaving.
func (s *Store) ReopenSaving(ctx context.Context, id int64) error {
	return s.setDismissed(ctx, `UPDATE savings_findings SET dismissed_at=NULL, dismiss_reason='' WHERE id=$1`, id)
}

func (s *Store) setDismissed(ctx context.Context, q string, args ...any) error {
	tag, err := s.Pool.Exec(ctx, q, args...)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}
