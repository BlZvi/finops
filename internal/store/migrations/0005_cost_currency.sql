-- +goose Up
-- Two charges with identical dimensions but different currencies must never merge.
ALTER TABLE cost_daily DROP CONSTRAINT cost_daily_pkey,
  ADD PRIMARY KEY (day, cloud, account_id, service, region, usage_type, tags_hash, currency);
CREATE INDEX cost_daily_allocation_first ON cost_daily (cloud, account_id, currency, tags_hash, day)
  WHERE usage_type='allocation';

-- +goose Down
DROP INDEX cost_daily_allocation_first;
ALTER TABLE cost_daily DROP CONSTRAINT cost_daily_pkey,
  ADD PRIMARY KEY (day, cloud, account_id, service, region, usage_type, tags_hash);
