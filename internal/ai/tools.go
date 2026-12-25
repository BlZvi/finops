package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	rowLimit  = 500
	maxOutput = 50 * 1024
)

var (
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`--[^\n]*`)
	startsRead   = regexp.MustCompile(`(?i)^(select|with)\b`)
	identRe      = regexp.MustCompile(`^[A-Za-z0-9_.\- ]{1,64}$`)
	dateRe       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// CheckSQL validates q as a single SELECT/WITH statement and returns it without comments or trailing ';'.
// This only gives friendlier errors; DB role grants are the real boundary.
func CheckSQL(q string) (string, error) {
	q = blockComment.ReplaceAllString(q, " ")
	q = lineComment.ReplaceAllString(q, " ")
	q = strings.TrimSpace(q)
	q = strings.TrimSpace(strings.TrimRight(q, "; \t\r\n"))
	if q == "" {
		return "", fmt.Errorf("empty query")
	}
	if strings.Contains(q, ";") {
		return "", fmt.Errorf("only a single statement is allowed")
	}
	if !startsRead.MatchString(q) {
		return "", fmt.Errorf("only SELECT or WITH queries are allowed")
	}
	return q, nil
}

// DBTools implements Executor on a pool connected as the read-only finops_ai role.
type DBTools struct{ Pool *pgxpool.Pool }

func schema(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var str = map[string]any{"type": "string"}

// Tools lists the tool definitions.
func (d *DBTools) Tools() []Tool {
	date := map[string]any{"type": "string", "description": "YYYY-MM-DD"}
	return []Tool{
		{"cost_summary", "Sum cost over [from,to] inclusive, grouped by service|region|account|cloud|tag:<key>. Excludes double-counted tag rows unless grouping by tag.",
			schema(map[string]any{"cloud": str, "account": str, "from": date, "to": date,
				"group_by": map[string]any{"type": "string", "description": "service|region|account|cloud|tag:<key>"}}, "from", "to", "group_by")},
		{"top_movers", "Services with the largest cost change between two periods.",
			schema(map[string]any{"from": date, "to": date, "compare_from": date, "compare_to": date, "limit": map[string]any{"type": "integer"}},
				"from", "to", "compare_from", "compare_to")},
		{"list_accounts", "List known accounts.", schema(map[string]any{})},
		{"budgets", "Latest snapshot of every budget.", schema(map[string]any{})},
		{"anomalies", "Cost anomalies, optionally within a date range.", schema(map[string]any{"from": date, "to": date})},
		{"run_sql", "Run one read-only SELECT/WITH query (max 500 rows).", schema(map[string]any{"query": str}, "query")},
	}
}

type argSet struct {
	Cloud, Account, From, To, GroupBy, CompareFrom, CompareTo, Query string
	Limit                                                            int
}

// Call dispatches a tool.
func (d *DBTools) Call(ctx context.Context, name string, raw json.RawMessage) (string, error) {
	var a argSet
	if len(raw) > 0 {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		get := func(k string) string { s, _ := m[k].(string); return s }
		a = argSet{Cloud: get("cloud"), Account: get("account"), From: get("from"), To: get("to"), GroupBy: get("group_by"),
			CompareFrom: get("compare_from"), CompareTo: get("compare_to"), Query: get("query")}
		if f, ok := m["limit"].(float64); ok {
			a.Limit = int(f)
		}
	}
	for _, dv := range []string{a.From, a.To, a.CompareFrom, a.CompareTo} {
		if dv != "" && !dateRe.MatchString(dv) {
			return "", fmt.Errorf("dates must be YYYY-MM-DD, got %q", dv)
		}
	}
	switch name {
	case "run_sql":
		return d.RunSQL(ctx, a.Query)
	case "list_accounts":
		return d.query(ctx, `SELECT cloud, account_id, name, parent_id, last_synced_at FROM accounts ORDER BY cloud, account_id`)
	case "budgets":
		return d.query(ctx, `SELECT DISTINCT ON (cloud, account_id, name) cloud, account_id, name, limit_amount, actual, forecast, currency, captured_at
			FROM budgets_snapshot ORDER BY cloud, account_id, name, captured_at DESC`)
	case "anomalies":
		if a.From == "" || a.To == "" {
			return d.query(ctx, `SELECT cloud, account_id, service, start_day, end_day, impact, source FROM anomalies ORDER BY detected_at DESC`)
		}
		return d.query(ctx, `SELECT cloud, account_id, service, start_day, end_day, impact, source FROM anomalies
			WHERE start_day <= $2::date AND coalesce(end_day,start_day) >= $1::date ORDER BY impact DESC`, a.From, a.To)
	case "cost_summary":
		return d.costSummary(ctx, a)
	case "top_movers":
		if a.From == "" || a.To == "" || a.CompareFrom == "" || a.CompareTo == "" {
			return "", fmt.Errorf("from, to, compare_from, compare_to are required")
		}
		if a.Limit <= 0 || a.Limit > 100 {
			a.Limit = 10
		}
		return d.query(ctx, `WITH cur AS (
			SELECT cloud, service, sum(cost) c FROM cost_daily WHERE usage_type NOT LIKE 'tag:%' AND day BETWEEN $1::date AND $2::date GROUP BY 1,2),
		prev AS (
			SELECT cloud, service, sum(cost) c FROM cost_daily WHERE usage_type NOT LIKE 'tag:%' AND day BETWEEN $3::date AND $4::date GROUP BY 1,2)
		SELECT coalesce(cur.cloud,prev.cloud) cloud, coalesce(cur.service,prev.service) service,
		  coalesce(cur.c,0) AS current, coalesce(prev.c,0) AS previous, coalesce(cur.c,0)-coalesce(prev.c,0) AS delta,
		  CASE WHEN coalesce(prev.c,0)=0 THEN NULL ELSE round(((coalesce(cur.c,0)-prev.c)/prev.c*100)::numeric,1) END AS pct
		FROM cur FULL JOIN prev USING (cloud, service)
		ORDER BY delta DESC LIMIT $5`, a.From, a.To, a.CompareFrom, a.CompareTo, a.Limit)
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func (d *DBTools) costSummary(ctx context.Context, a argSet) (string, error) {
	if a.From == "" || a.To == "" {
		return "", fmt.Errorf("from and to are required")
	}
	where := []string{"day BETWEEN $1::date AND $2::date"}
	args := []any{a.From, a.To}
	var col string
	switch {
	case a.GroupBy == "service", a.GroupBy == "region", a.GroupBy == "cloud":
		col = a.GroupBy
		where = append(where, "usage_type NOT LIKE 'tag:%'")
	case a.GroupBy == "account":
		col = "account_id"
		where = append(where, "usage_type NOT LIKE 'tag:%'")
	case strings.HasPrefix(a.GroupBy, "tag:"):
		key := strings.TrimPrefix(a.GroupBy, "tag:")
		if !identRe.MatchString(key) {
			return "", fmt.Errorf("invalid tag key")
		}
		args = append(args, key)
		col = fmt.Sprintf("tags->>$%d", len(args))
		where = append(where, fmt.Sprintf("usage_type = 'tag:' || $%d", len(args)))
	default:
		return "", fmt.Errorf("group_by must be service|region|account|cloud|tag:<key>")
	}
	if a.Cloud != "" {
		args = append(args, a.Cloud)
		where = append(where, fmt.Sprintf("cloud = $%d", len(args)))
	}
	if a.Account != "" {
		args = append(args, a.Account)
		where = append(where, fmt.Sprintf("account_id = $%d", len(args)))
	}
	q := fmt.Sprintf(`SELECT %s AS grp, currency, sum(cost) AS cost FROM cost_daily WHERE %s GROUP BY 1,2 ORDER BY cost DESC`, col, strings.Join(where, " AND "))
	return d.query(ctx, q, args...)
}

// RunSQL runs a validated read-only query inside a READ ONLY transaction, wrapped with a row limit.
func (d *DBTools) RunSQL(ctx context.Context, q string) (string, error) {
	q, err := CheckSQL(q)
	if err != nil {
		return "", err
	}
	return d.query(ctx, q)
}

func (d *DBTools) query(ctx context.Context, q string, args ...any) (string, error) {
	tx, err := d.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, fmt.Sprintf("SELECT * FROM (%s) t LIMIT %d", q, rowLimit), args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	fds := rows.FieldDescriptions()
	var out []map[string]any
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return "", err
		}
		m := make(map[string]any, len(vals))
		for i, v := range vals {
			m[fds[i].Name] = v
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	if len(b) > maxOutput {
		return string(b[:maxOutput]) + "…[truncated]", nil
	}
	return string(b), nil
}
