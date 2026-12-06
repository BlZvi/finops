-- +goose Up
CREATE TABLE connections (
  id text PRIMARY KEY,
  cloud text NOT NULL CHECK (cloud IN ('aws','azure','gcp')),
  name text NOT NULL UNIQUE,
  method text NOT NULL,
  mode text NOT NULL CHECK (mode IN ('read','write')),
  spec jsonb NOT NULL DEFAULT '{}',
  secret text,
  discover bool NOT NULL DEFAULT false,
  enabled bool NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE accounts (
  cloud text NOT NULL,
  account_id text NOT NULL,
  name text NOT NULL DEFAULT '',
  connection_id text REFERENCES connections(id) ON DELETE SET NULL,
  write_connection_id text REFERENCES connections(id) ON DELETE SET NULL,
  parent_id text,
  tags jsonb NOT NULL DEFAULT '{}',
  last_synced_at timestamptz,
  PRIMARY KEY (cloud, account_id)
);

CREATE TABLE cost_daily (
  day date NOT NULL,
  cloud text NOT NULL,
  account_id text NOT NULL,
  service text NOT NULL,
  region text NOT NULL DEFAULT '',
  usage_type text NOT NULL DEFAULT '',
  tags jsonb NOT NULL DEFAULT '{}',
  cost numeric(18,6) NOT NULL,
  currency text NOT NULL DEFAULT 'USD',
  tags_hash text GENERATED ALWAYS AS (md5(tags::text)) STORED,
  PRIMARY KEY (day, cloud, account_id, service, region, usage_type, tags_hash)
);
CREATE INDEX cost_daily_acct_day ON cost_daily (cloud, account_id, day);
CREATE INDEX cost_daily_tags ON cost_daily USING GIN (tags);

CREATE TABLE budgets_snapshot (
  cloud text NOT NULL,
  account_id text NOT NULL,
  name text NOT NULL,
  limit_amount numeric(18,2),
  actual numeric(18,2),
  forecast numeric(18,2),
  currency text NOT NULL DEFAULT 'USD',
  captured_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX budgets_snapshot_idx ON budgets_snapshot (cloud, account_id, name, captured_at DESC);

CREATE TABLE anomalies (
  id text PRIMARY KEY,
  cloud text NOT NULL,
  account_id text NOT NULL,
  service text NOT NULL DEFAULT '',
  start_day date,
  end_day date,
  impact numeric(18,2),
  detected_at timestamptz NOT NULL DEFAULT now(),
  source text NOT NULL DEFAULT ''
);

CREATE TABLE sync_runs (
  id bigserial PRIMARY KEY,
  connection_id text NOT NULL,
  started_at timestamptz NOT NULL,
  finished_at timestamptz,
  status text NOT NULL CHECK (status IN ('ok','partial','error')),
  error text,
  rows int NOT NULL DEFAULT 0
);

CREATE TABLE rules (
  id text PRIMARY KEY,
  name text NOT NULL UNIQUE,
  kind text NOT NULL CHECK (kind IN ('budget','anomaly_monitor','report_export')),
  target jsonb NOT NULL DEFAULT '{}',
  params jsonb NOT NULL DEFAULT '{}',
  enabled bool NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rule_applications (
  rule_id text NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
  cloud text NOT NULL,
  account_id text NOT NULL,
  external_id text NOT NULL DEFAULT '',
  status text NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now(),
  error text,
  PRIMARY KEY (rule_id, cloud, account_id)
);

CREATE TABLE notification_channels (
  id text PRIMARY KEY,
  name text NOT NULL UNIQUE,
  kind text NOT NULL CHECK (kind IN ('slack_webhook','slack_bot','webhook')),
  secret text,
  config jsonb NOT NULL DEFAULT '{}',
  events text[] NOT NULL DEFAULT '{}'
);

CREATE TABLE ai_runs (
  id bigserial PRIMARY KEY,
  question text NOT NULL,
  model text NOT NULL,
  answer text NOT NULL,
  sql_log jsonb NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL DEFAULT now()
);

-- Read-only roles; LOGIN and passwords are assigned by deployment.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'finops_grafana') THEN
    CREATE ROLE finops_grafana NOLOGIN;
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'finops_ai') THEN
    CREATE ROLE finops_ai NOLOGIN;
  END IF;
END
$$;
-- +goose StatementEnd

GRANT SELECT ON cost_daily, accounts, budgets_snapshot, anomalies, sync_runs, rule_applications TO finops_grafana;
GRANT SELECT ON cost_daily, accounts, budgets_snapshot, anomalies, sync_runs, rule_applications TO finops_ai;
ALTER ROLE finops_ai SET statement_timeout = '15s';
ALTER ROLE finops_ai SET default_transaction_read_only = on;
-- rules are readable by Grafana for the rule-status panels (name only via the view)
CREATE VIEW rules_public AS SELECT id, name, kind, enabled FROM rules;
GRANT SELECT ON rules_public TO finops_grafana, finops_ai;
-- connection names only; connections itself (spec, secret) stays unreadable
CREATE VIEW connections_public AS SELECT id, name, cloud, mode, enabled FROM connections;
GRANT SELECT ON connections_public TO finops_grafana, finops_ai;

-- +goose Down
DROP VIEW connections_public;
DROP VIEW rules_public;
DROP TABLE ai_runs, notification_channels, rule_applications, rules, sync_runs, anomalies, budgets_snapshot, cost_daily, accounts, connections;
