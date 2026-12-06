-- +goose Up
-- When the billed "slow" passes (tag breakdowns, provider anomaly lookups) last completed per account,
-- and how many billed API requests each sync run made (Cost Explorer is $0.01 per request).
ALTER TABLE accounts ADD COLUMN slow_synced_at timestamptz;
ALTER TABLE sync_runs ADD COLUMN billed_requests int NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE sync_runs DROP COLUMN billed_requests;
ALTER TABLE accounts DROP COLUMN slow_synced_at;
