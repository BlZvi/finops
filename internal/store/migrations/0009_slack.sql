-- +goose Up
-- The key identifies one notification, including owner, recipient and scope.
-- A lease covers the gap between the two Slack calls and recording delivery.
-- No grants to reporting roles: this table contains private Slack identities.
CREATE TABLE slack_notices (
    id text PRIMARY KEY,
    subject jsonb NOT NULL,
    deadline timestamptz NOT NULL,
    attempts int NOT NULL DEFAULT 1,
    retry_after timestamptz NOT NULL DEFAULT now() + interval '2 minutes',
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at timestamptz,
    channel_id text NOT NULL DEFAULT '',
    message_ts text NOT NULL DEFAULT '',
    decision text NOT NULL DEFAULT '' CHECK (decision IN ('','extend_24h','acknowledge','approve_stop')),
    actor text NOT NULL DEFAULT '',
    decided_at timestamptz,
    proposed_expiry timestamptz
);
CREATE INDEX slack_notices_recent ON slack_notices (created_at DESC);

-- +goose Down
DROP TABLE slack_notices;
