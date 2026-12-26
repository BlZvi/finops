-- +goose Up
-- When each budget runs out at the average daily spend of the last 7 days of this month.
-- Read by the dashboards and the daily Slack report.
CREATE VIEW budget_burn AS
WITH latest AS (
  SELECT DISTINCT ON (cloud, account_id, name) * FROM budgets_snapshot
  WHERE captured_at > now() - interval '3 days' ORDER BY cloud, account_id, name, captured_at DESC
), base AS (
  SELECT DISTINCT ON (b.cloud, b.account_id, b.name) b.cloud, b.account_id, b.name, b.actual, b.captured_at
  FROM budgets_snapshot b JOIN latest l USING (cloud, account_id, name)
  WHERE b.captured_at >= greatest(l.captured_at - interval '7 days', date_trunc('month', l.captured_at)) AND b.actual <= l.actual
  ORDER BY b.cloud, b.account_id, b.name, b.captured_at
), r AS (
  SELECT l.*, CASE WHEN l.captured_at - base.captured_at >= interval '1 day' THEN
    (l.actual - base.actual)::float8 / (extract(epoch FROM l.captured_at - base.captured_at)::float8 / 86400) END AS rate
  FROM latest l LEFT JOIN base USING (cloud, account_id, name)
), o AS (
  SELECT r.*, CASE WHEN actual < limit_amount AND rate > 0 AND (limit_amount - actual)::float8 / rate < 3650
    THEN (captured_at + (limit_amount - actual)::float8 / rate * interval '1 day')::date END AS out_on FROM r
)
SELECT cloud, account_id, name,
  CASE WHEN coalesce(limit_amount, 0) <= 0 THEN 'no limit' WHEN actual >= limit_amount THEN 'exceeded'
    WHEN rate IS NULL THEN 'not enough data'
    WHEN out_on < (date_trunc('month', now()) + interval '1 month')::date THEN 'this month' ELSE 'later' END AS status,
  out_on, actual, limit_amount, round(rate::numeric, 2) AS per_day, currency
FROM o;
GRANT SELECT ON budget_burn TO finops_grafana, finops_ai;

-- Daily cost per value of one tag key over [from_day, to_day). value '' is the untagged rest, so the
-- rows of an account always add up to its total. Allocation accounts know only owner and project.
-- Tag rows are refreshed less often than totals: days after the last tag pass are left out, or
-- they would look untagged.
-- +goose StatementBegin
CREATE FUNCTION showback(dimension text, from_day date, to_day date)
RETURNS TABLE (day date, cloud text, account_id text, currency text, value text, cost numeric)
LANGUAGE sql STABLE AS $$
  WITH base AS (
    SELECT d.day, d.cloud, d.account_id, d.currency, d.usage_type, d.tags, d.cost
    FROM cost_daily d JOIN accounts a ON a.cloud = d.cloud AND a.account_id = d.account_id
    WHERE d.day >= from_day AND d.day < to_day
      AND (d.usage_type = 'allocation' OR d.day < (a.slow_synced_at AT TIME ZONE 'UTC')::date)
  ), tagged AS (
    SELECT b.day, b.cloud, b.account_id, b.currency,
      CASE WHEN b.usage_type = 'allocation' THEN b.tags->>lower(dimension) ELSE b.tags->>dimension END AS value, sum(b.cost) AS cost
    FROM base b
    WHERE b.usage_type = 'tag:' || dimension OR (b.usage_type = 'allocation' AND lower(dimension) IN ('owner', 'project'))
    GROUP BY 1, 2, 3, 4, 5
  ), total AS (
    SELECT b.day, b.cloud, b.account_id, b.currency, sum(b.cost) AS cost
    FROM base b WHERE b.usage_type NOT LIKE 'tag:%' GROUP BY 1, 2, 3, 4
  ), named AS (
    SELECT * FROM tagged t WHERE t.value <> ''
  )
  SELECT n.day, n.cloud, n.account_id, n.currency, n.value, n.cost FROM named n
  UNION ALL
  SELECT t.day, t.cloud, t.account_id, t.currency, '', t.cost - coalesce(sum(n.cost), 0)
  FROM total t LEFT JOIN named n ON n.day = t.day AND n.cloud = t.cloud AND n.account_id = t.account_id AND n.currency = t.currency
  GROUP BY t.day, t.cloud, t.account_id, t.currency, t.cost
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION showback(text, date, date);
DROP VIEW budget_burn;
