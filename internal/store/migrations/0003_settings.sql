-- +goose Up
-- Small key/value table the platform records facts in (e.g. which cost metric the history uses).
CREATE TABLE settings (
  key text PRIMARY KEY,
  value text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);
GRANT SELECT ON settings TO finops_grafana, finops_ai;

-- +goose Down
DROP TABLE settings;
