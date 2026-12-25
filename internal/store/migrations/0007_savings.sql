-- +goose Up
-- Savings backlog: one row per wasteful resource, kept after it is gone or dismissed.
CREATE TABLE savings_findings (
  id bigserial PRIMARY KEY,
  cloud text NOT NULL,
  account_id text NOT NULL,
  kind text NOT NULL,
  region text NOT NULL DEFAULT '',
  resource_id text NOT NULL,
  name text NOT NULL DEFAULT '',
  owner text NOT NULL DEFAULT '',
  detail text NOT NULL DEFAULT '',
  monthly_saving numeric(18,2),  -- estimate in USD at list price; NULL = unknown
  confidence text NOT NULL CHECK (confidence IN ('likely','review')),
  first_seen timestamptz NOT NULL DEFAULT now(),
  last_seen timestamptz NOT NULL DEFAULT now(),
  resolved_at timestamptz,
  dismissed_at timestamptz,
  dismiss_reason text NOT NULL DEFAULT '',
  status text GENERATED ALWAYS AS (CASE WHEN dismissed_at IS NOT NULL THEN 'dismissed'
    WHEN resolved_at IS NOT NULL THEN 'resolved' ELSE 'open' END) STORED,
  UNIQUE (cloud, account_id, kind, region, resource_id)
);
GRANT SELECT ON savings_findings TO finops_grafana, finops_ai;

-- +goose Down
DROP TABLE savings_findings;
