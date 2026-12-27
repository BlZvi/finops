package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// SlackSubject is the immutable scope a Slack member reviewed. It contains no
// tokens or callback URLs. In particular a billing group cannot identify a VM.
type SlackSubject struct {
	Team      string `json:"team"`
	Recipient string `json:"recipient"`
	Owner     string `json:"owner"`
	Kind      string `json:"kind"`
	Cloud     string `json:"cloud"`
	Account   string `json:"account"`
	Project   string `json:"project,omitempty"`
	Currency  string `json:"currency,omitempty"`
	TTL       string `json:"ttl,omitempty"`
	Expiry    string `json:"expiry,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Finding   string `json:"finding,omitempty"`
	Snapshot  string `json:"snapshot,omitempty"`
}

// SlackNotice doubles as the operator audit record. Only the decision fields
// can change once Slack has acknowledged delivery, and only once.
type SlackNotice struct {
	ID             string       `json:"id"`
	Subject        SlackSubject `json:"subject"`
	Deadline       time.Time    `json:"deadline"`
	Attempts       int          `json:"attempts"`
	State          string       `json:"state,omitempty"`
	SentAt         *time.Time   `json:"sent_at,omitempty"`
	Channel        string       `json:"channel,omitempty"`
	MessageTS      string       `json:"message_ts,omitempty"`
	Decision       string       `json:"decision,omitempty"`
	Actor          string       `json:"actor,omitempty"`
	DecidedAt      *time.Time   `json:"decided_at,omitempty"`
	ProposedExpiry *time.Time   `json:"proposed_expiry,omitempty"`
}

// ClaimSlackNotice serializes overlapping sweeps, including across replicas.
// Failed attempts can be reclaimed on a later sweep if the notice still applies.
func (s *Store) ClaimSlackNotice(ctx context.Context, n SlackNotice) (int, error) {
	var attempt int
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO slack_notices AS n (id,subject,deadline)
		SELECT $1,$2::jsonb,$3::timestamptz WHERE $3::timestamptz > now()
		ON CONFLICT (id) DO UPDATE SET
		  attempts=n.attempts+1, retry_after=excluded.retry_after, deadline=excluded.deadline
		WHERE n.sent_at IS NULL AND n.retry_after <= now() AND n.subject=excluded.subject
		RETURNING attempts`, n.ID, n.Subject, n.Deadline).Scan(&attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return attempt, err
}

func (s *Store) MarkSlackSent(ctx context.Context, id string, attempt int, channel, ts string) error {
	t, err := s.Pool.Exec(ctx, `UPDATE slack_notices SET sent_at=now(),channel_id=$3,message_ts=$4
		WHERE id=$1 AND attempts=$2 AND sent_at IS NULL`, id, attempt, channel, ts)
	if err == nil && t.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}

const slackNoticeQuery = `SELECT id,subject,deadline,attempts,sent_at,channel_id,message_ts,decision,actor,decided_at,proposed_expiry,
	CASE WHEN sent_at IS NULL THEN 'unconfirmed'
	     WHEN subject->>'kind'='tags' THEN 'delivered'
	     WHEN decision<>'' THEN 'recorded'
	     WHEN deadline<=now() THEN 'expired'
	     ELSE 'pending' END
	FROM slack_notices`

func scanSlackNotice(r pgx.CollectableRow) (SlackNotice, error) {
	var n SlackNotice
	err := r.Scan(&n.ID, &n.Subject, &n.Deadline, &n.Attempts, &n.SentAt, &n.Channel, &n.MessageTS, &n.Decision, &n.Actor, &n.DecidedAt, &n.ProposedExpiry, &n.State)
	return n, err
}

func (s *Store) SlackNotice(ctx context.Context, id string) (SlackNotice, error) {
	rows, err := s.Pool.Query(ctx, slackNoticeQuery+` WHERE id=$1`, id)
	if err != nil {
		return SlackNotice{}, err
	}
	return pgx.CollectOneRow(rows, scanSlackNotice)
}

func (s *Store) SlackNotices(ctx context.Context, limit int) ([]SlackNotice, error) {
	rows, err := s.Pool.Query(ctx, slackNoticeQuery+` ORDER BY coalesce(decided_at, sent_at, created_at) DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSlackNotice)
}

// DecideSlackNotice uses the database clock and a compare-and-set so two
// deliveries of the same interactive event can never both be accepted.
func (s *Store) DecideSlackNotice(ctx context.Context, n SlackNotice) (bool, error) {
	t, err := s.Pool.Exec(ctx, `UPDATE slack_notices SET decision=$2,actor=$3,decided_at=now(),proposed_expiry=$4
		WHERE id=$1 AND decision='' AND sent_at IS NOT NULL AND deadline>now()
		 AND subject->>'recipient'=$3 AND subject->>'team'=$5 AND channel_id=$6 AND message_ts=$7`,
		n.ID, n.Decision, n.Actor, n.ProposedExpiry, n.Subject.Team, n.Channel, n.MessageTS)
	return t.RowsAffected() == 1, err
}
