package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Connection is a stored connection row.
type Connection struct {
	ID, Cloud, Name, Method, Mode string
	Spec                          json.RawMessage
	Secret                        string
	Worker                        string // "" = default instance
	Discover, Enabled             bool
}

const connCols = `id, cloud, name, method, mode, spec, coalesce(secret,''), coalesce(worker,''), discover, enabled`

func scanConn(r pgx.Row) (Connection, error) {
	var c Connection
	err := r.Scan(&c.ID, &c.Cloud, &c.Name, &c.Method, &c.Mode, &c.Spec, &c.Secret, &c.Worker, &c.Discover, &c.Enabled)
	if err == pgx.ErrNoRows {
		err = ErrNotFound
	}
	return c, err
}

// UpsertConnection inserts or updates by name.
func (s *Store) UpsertConnection(ctx context.Context, c Connection) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO connections (id,cloud,name,method,mode,spec,secret,worker,discover,enabled)
		VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''),$9,$10)
		ON CONFLICT (name) DO UPDATE SET cloud=$2, method=$4, mode=$5, spec=$6, secret=NULLIF($7,''), worker=NULLIF($8,''), discover=$9, enabled=$10`,
		c.ID, c.Cloud, c.Name, c.Method, c.Mode, c.Spec, c.Secret, c.Worker, c.Discover, c.Enabled)
	return err
}

// GetConnection returns a connection by name.
func (s *Store) GetConnection(ctx context.Context, name string) (Connection, error) {
	return scanConn(s.Pool.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE name=$1`, name))
}

// GetConnectionByID returns a connection by id.
func (s *Store) GetConnectionByID(ctx context.Context, id string) (Connection, error) {
	return scanConn(s.Pool.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE id=$1`, id))
}

// ListConnections lists connections; mode "" means all; onlyEnabled filters.
func (s *Store) ListConnections(ctx context.Context, mode string, onlyEnabled bool) ([]Connection, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+connCols+` FROM connections
		WHERE ($1='' OR mode=$1) AND (NOT $2 OR enabled) ORDER BY name`, mode, onlyEnabled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scanConn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteConnection removes a connection by name.
func (s *Store) DeleteConnection(ctx context.Context, name string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM connections WHERE name=$1`, name)
	return err
}

// Account is a stored account row.
type Account struct {
	Cloud, ID, Name, ConnectionID, WriteConnectionID, ParentID string
	Tags                                                       map[string]string
}

// UpsertAccount stores an account discovered or configured by a connection.
// mode "read" sets connection_id; "write" sets write_connection_id.
func (s *Store) UpsertAccount(ctx context.Context, a Account, mode string) error {
	tags, _ := json.Marshal(a.Tags)
	if a.Tags == nil {
		tags = []byte("{}")
	}
	if mode == "write" {
		_, err := s.Pool.Exec(ctx, `INSERT INTO accounts (cloud,account_id,name,write_connection_id,parent_id,tags)
			VALUES ($1,$2,$3,$4,NULLIF($5,''),$6)
			ON CONFLICT (cloud,account_id) DO UPDATE SET write_connection_id=$4`,
			a.Cloud, a.ID, a.Name, a.ConnectionID, a.ParentID, tags)
		return err
	}
	// A legacy sync and an allocation sync replace different base dimensions.
	// Never let either silently replace an active reader's incompatible data.
	result, err := s.Pool.Exec(ctx, `INSERT INTO accounts (cloud,account_id,name,connection_id,parent_id,tags)
		VALUES ($1,$2,$3,$4,NULLIF($5,''),$6)
		ON CONFLICT (cloud,account_id) DO UPDATE SET name=$3, connection_id=$4, parent_id=NULLIF($5,''), tags=$6
		WHERE NOT EXISTS (
			SELECT 1 FROM connections prev JOIN connections incoming ON incoming.id=$4
			WHERE prev.id=accounts.connection_id AND prev.enabled
			  AND (prev.spec->'params'->>'billing_mode') IS DISTINCT FROM (incoming.spec->'params'->>'billing_mode')
		)`,
		a.Cloud, a.ID, a.Name, a.ConnectionID, a.ParentID, tags)
	if err == nil && result.RowsAffected() == 0 {
		return fmt.Errorf("account %s/%s already has an enabled reader using another billing mode", a.Cloud, a.ID)
	}
	return err
}

// ListAccounts returns all accounts.
func (s *Store) ListAccounts(ctx context.Context) ([]Account, error) {
	rows, err := s.Pool.Query(ctx, `SELECT cloud, account_id, name, coalesce(connection_id,''),
		coalesce(write_connection_id,''), coalesce(parent_id,''), tags FROM accounts ORDER BY cloud, account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.Cloud, &a.ID, &a.Name, &a.ConnectionID, &a.WriteConnectionID, &a.ParentID, &a.Tags); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// TouchAccount sets last_synced_at.
func (s *Store) TouchAccount(ctx context.Context, cloud, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE accounts SET last_synced_at=now() WHERE cloud=$1 AND account_id=$2`, cloud, id)
	return err
}

// ReplaceCosts deletes rows with day >= from for the account, then copies the new ones, atomically.
// replaceTags=false leaves the existing tag-breakdown rows (usage_type 'tag:%') untouched, for
// runs that skipped the tag passes; rows passed in with a tag usage_type are then ignored.
func (s *Store) ReplaceCosts(ctx context.Context, cloud, account string, from time.Time, rows []core.CostRow, replaceTags bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	del := `DELETE FROM cost_daily WHERE cloud=$1 AND account_id=$2 AND day >= $3`
	if !replaceTags {
		del += ` AND usage_type NOT LIKE 'tag:%'`
	}
	if _, err := tx.Exec(ctx, del, cloud, account, from); err != nil {
		return err
	}
	// Collapse duplicate keys (same PK) by summing, so COPY cannot violate the PK.
	type key struct {
		day                string
		svc, region, usage string
		tags, currency     string
	}
	agg := map[key]*core.CostRow{}
	var order []key
	for i := range rows {
		r := rows[i]
		if !replaceTags && strings.HasPrefix(r.UsageType, "tag:") {
			continue
		}
		tj, _ := json.Marshal(r.Tags)
		if r.Tags == nil {
			tj = []byte("{}")
		}
		if r.Currency == "" {
			r.Currency = "USD"
		}
		k := key{r.Day.Format("2006-01-02"), r.Service, r.Region, r.UsageType, string(tj), r.Currency}
		if e, ok := agg[k]; ok {
			e.Cost += r.Cost
			continue
		}
		agg[k] = &r
		order = append(order, k)
	}
	data := make([][]any, 0, len(order))
	for _, k := range order {
		r := agg[k]
		if r.Day.Before(from) {
			continue
		}
		data = append(data, []any{r.Day, cloud, account, k.svc, k.region, k.usage, []byte(k.tags), r.Cost, k.currency})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"cost_daily"},
		[]string{"day", "cloud", "account_id", "service", "region", "usage_type", "tags", "cost", "currency"},
		pgx.CopyFromRows(data)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SyncRun is a recorded sync outcome.
type SyncRun struct {
	ConnectionID string
	Started      time.Time
	Status       string
	Error        string
	Rows         int
	Billed       int // billed API requests made by this run
}

// InsertSyncRun records a run finished now and drops history older than 90 days. The last good
// run of every connection stays, because the staleness check needs it.
func (s *Store) InsertSyncRun(ctx context.Context, r SyncRun) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO sync_runs (connection_id, started_at, finished_at, status, error, rows, billed_requests)
		VALUES ($1,$2,now(),$3,NULLIF($4,''),$5,$6)`, r.ConnectionID, r.Started, r.Status, r.Error, r.Rows, r.Billed)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM sync_runs s WHERE started_at < now() - interval '90 days' AND (status = 'error'
		OR EXISTS (SELECT 1 FROM sync_runs n WHERE n.connection_id = s.connection_id AND n.started_at > s.started_at AND n.status <> 'error'))`)
	return err
}

// LastSync returns the latest finished sync time (zero if none).
func (s *Store) LastSync(ctx context.Context) (time.Time, error) {
	var t *time.Time
	if err := s.Pool.QueryRow(ctx, `SELECT max(finished_at) FROM sync_runs`).Scan(&t); err != nil {
		return time.Time{}, err
	}
	if t == nil {
		return time.Time{}, nil
	}
	return *t, nil
}

// SaveBudgets appends a snapshot of budgets.
func (s *Store) SaveBudgets(ctx context.Context, cloud, account string, bs []core.Budget) error {
	for _, b := range bs {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO budgets_snapshot (cloud,account_id,name,limit_amount,actual,forecast,currency)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, cloud, account, b.Name, b.Limit, b.Actual, b.Forecast, b.Currency); err != nil {
			return err
		}
	}
	return nil
}

// dayOrNull keeps an unset day (an anomaly that is still ongoing) out of the year 1.
func dayOrNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// SaveAnomalies upserts anomalies and returns those that were new.
func (s *Store) SaveAnomalies(ctx context.Context, cloud, account string, as []core.Anomaly) ([]core.Anomaly, error) {
	var fresh []core.Anomaly
	for _, a := range as {
		var isNew bool
		// xmax is 0 only on a row this statement inserted.
		err := s.Pool.QueryRow(ctx, `INSERT INTO anomalies (id,cloud,account_id,service,start_day,end_day,impact,source)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (id) DO UPDATE SET service=$4, start_day=$5, end_day=$6, impact=$7
			RETURNING xmax = 0`,
			a.ID, cloud, account, a.Service, dayOrNull(a.StartDay), dayOrNull(a.EndDay), a.Impact, a.Source).Scan(&isNew)
		if err != nil {
			return nil, err
		}
		if isNew {
			fresh = append(fresh, a)
		}
	}
	return fresh, nil
}

// workload names what a cost_daily row pays for: its service, or the project and owner for
// allocation rows, which have no service.
const workload = `CASE WHEN usage_type='allocation' THEN coalesce(nullif(tags->>'project',''),'no project')
	|| ' (' || coalesce(nullif(tags->>'owner',''),'no owner') || ')' ELSE service END`

// DailyServiceCosts returns daily cost series per service or workload (no tag rows) for the account since from.
func (s *Store) DailyServiceCosts(ctx context.Context, cloud, account string, from time.Time) (map[string]map[string]float64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+workload+`, day::text, sum(cost)::float8 FROM cost_daily
		WHERE cloud=$1 AND account_id=$2 AND day>=$3 AND usage_type NOT LIKE 'tag:%'
		GROUP BY 1,2`, cloud, account, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]float64{}
	for rows.Next() {
		var svc, day string
		var c float64
		if err := rows.Scan(&svc, &day, &c); err != nil {
			return nil, err
		}
		if out[svc] == nil {
			out[svc] = map[string]float64{}
		}
		out[svc][day] = c
	}
	return out, rows.Err()
}

// Rule is a stored rule.
type Rule struct {
	ID, Name, Kind string
	Target, Params json.RawMessage
	Enabled        bool
}

// UpsertRule inserts or updates by name and returns the stored rule.
func (s *Store) UpsertRule(ctx context.Context, r Rule) (Rule, error) {
	err := s.Pool.QueryRow(ctx, `INSERT INTO rules (id,name,kind,target,params,enabled) VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (name) DO UPDATE SET kind=$3, target=$4, params=$5, enabled=$6
		RETURNING id`, r.ID, r.Name, r.Kind, r.Target, r.Params, r.Enabled).Scan(&r.ID)
	return r, err
}

// ListRules lists rules.
func (s *Store) ListRules(ctx context.Context) ([]Rule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,kind,target,params,enabled FROM rules ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Target, &r.Params, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRule returns a rule by name.
func (s *Store) GetRule(ctx context.Context, name string) (Rule, error) {
	var r Rule
	err := s.Pool.QueryRow(ctx, `SELECT id,name,kind,target,params,enabled FROM rules WHERE name=$1`, name).
		Scan(&r.ID, &r.Name, &r.Kind, &r.Target, &r.Params, &r.Enabled)
	if err == pgx.ErrNoRows {
		err = ErrNotFound
	}
	return r, err
}

// DeleteRule removes a rule (applications cascade).
func (s *Store) DeleteRule(ctx context.Context, name string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM rules WHERE name=$1`, name)
	return err
}

// Application is a rule application record.
type Application struct {
	RuleID, Cloud, AccountID, ExternalID, Status, Error string
	AppliedAt                                           time.Time
}

// SaveApplication upserts an application.
func (s *Store) SaveApplication(ctx context.Context, a Application) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO rule_applications (rule_id,cloud,account_id,external_id,status,error)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''))
		ON CONFLICT (rule_id,cloud,account_id) DO UPDATE SET external_id=$4,status=$5,error=NULLIF($6,''),applied_at=now()`,
		a.RuleID, a.Cloud, a.AccountID, a.ExternalID, a.Status, a.Error)
	return err
}

// ListApplications lists applications for a rule.
func (s *Store) ListApplications(ctx context.Context, ruleID string) ([]Application, error) {
	rows, err := s.Pool.Query(ctx, `SELECT rule_id,cloud,account_id,external_id,status,coalesce(error,''),applied_at
		FROM rule_applications WHERE rule_id=$1`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		var a Application
		if err := rows.Scan(&a.RuleID, &a.Cloud, &a.AccountID, &a.ExternalID, &a.Status, &a.Error, &a.AppliedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteApplication removes one application record.
func (s *Store) DeleteApplication(ctx context.Context, ruleID, cloud, account string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM rule_applications WHERE rule_id=$1 AND cloud=$2 AND account_id=$3`, ruleID, cloud, account)
	return err
}

// Channel is a notification channel row.
type Channel struct {
	ID, Name, Kind, Secret string
	Config                 json.RawMessage
	Events                 []string
}

// UpsertChannel inserts or updates by name.
func (s *Store) UpsertChannel(ctx context.Context, c Channel) error {
	if c.Events == nil {
		c.Events = []string{}
	}
	if c.Config == nil {
		c.Config = json.RawMessage("{}")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO notification_channels (id,name,kind,secret,config,events) VALUES ($1,$2,$3,NULLIF($4,''),$5,$6)
		ON CONFLICT (name) DO UPDATE SET kind=$3, secret=NULLIF($4,''), config=$5, events=$6`,
		c.ID, c.Name, c.Kind, c.Secret, c.Config, c.Events)
	return err
}

// ListChannels lists channels.
func (s *Store) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,kind,coalesce(secret,''),config,events FROM notification_channels ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Secret, &c.Config, &c.Events); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveAIRun records an AI run.
func (s *Store) SaveAIRun(ctx context.Context, question, model, answer string, sqlLog any) error {
	b, _ := json.Marshal(sqlLog)
	_, err := s.Pool.Exec(ctx, `INSERT INTO ai_runs (question,model,answer,sql_log) VALUES ($1,$2,$3,$4)`, question, model, answer, b)
	return err
}

// SlowSyncedAt returns when the billed slow passes last completed for the account (zero if never).
func (s *Store) SlowSyncedAt(ctx context.Context, cloud, id string) (time.Time, error) {
	var t *time.Time
	err := s.Pool.QueryRow(ctx, `SELECT slow_synced_at FROM accounts WHERE cloud=$1 AND account_id=$2`, cloud, id).Scan(&t)
	if err == pgx.ErrNoRows || (err == nil && t == nil) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return *t, err
}

// SyncedAt returns when the account's costs were last collected (zero if never).
func (s *Store) SyncedAt(ctx context.Context, cloud, id string) (time.Time, error) {
	var t *time.Time
	err := s.Pool.QueryRow(ctx, `SELECT last_synced_at FROM accounts WHERE cloud=$1 AND account_id=$2`, cloud, id).Scan(&t)
	if err == pgx.ErrNoRows || (err == nil && t == nil) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return *t, nil
}

// SpendSince sums stored cost from a day on. complete is false when collection started after that
// day, so the sum would be too low.
func (s *Store) SpendSince(ctx context.Context, cloud, id string, from time.Time) (spend float64, currency string, complete bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT coalesce(sum(cost),0)::float8, coalesce(max(currency),'USD'),
		EXISTS (SELECT FROM cost_daily WHERE cloud=$1 AND account_id=$2 AND day<=$3)
		FROM cost_daily WHERE cloud=$1 AND account_id=$2 AND day>=$3 AND usage_type NOT LIKE 'tag:%'`, cloud, id, from).
		Scan(&spend, &currency, &complete)
	return
}

// TouchSlow records that the slow passes just completed for the account.
func (s *Store) TouchSlow(ctx context.Context, cloud, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE accounts SET slow_synced_at=now() WHERE cloud=$1 AND account_id=$2`, cloud, id)
	return err
}

// StaleConn is an enabled read connection without a successful sync since the cutoff.
type StaleConn struct {
	ID, Name, Cloud, Worker string
	LastOK                  time.Time // zero = never succeeded
}

// StaleConnections returns enabled read connections whose last ok/partial sync finished before
// cutoff (or that never succeeded and were created before cutoff). Connections that keep failing
// therefore show up here too. worker==nil checks every connection; otherwise only those pinned to
// *worker ("" = the default instance's unpinned ones).
func (s *Store) StaleConnections(ctx context.Context, cutoff time.Time, worker *string) ([]StaleConn, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT c.id, c.name, c.cloud, coalesce(c.worker,''),
		       max(r.finished_at) FILTER (WHERE r.status IN ('ok','partial'))
		FROM connections c LEFT JOIN sync_runs r ON r.connection_id = c.id
		WHERE c.enabled AND c.mode = 'read' AND ($1::text IS NULL OR coalesce(c.worker,'') = $1::text)
		GROUP BY c.id, c.name, c.cloud, c.worker, c.created_at
		HAVING coalesce(max(r.finished_at) FILTER (WHERE r.status IN ('ok','partial')), c.created_at) < $2
		ORDER BY c.name`, worker, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StaleConn
	for rows.Next() {
		var c StaleConn
		var last *time.Time
		if err := rows.Scan(&c.ID, &c.Name, &c.Cloud, &c.Worker, &last); err != nil {
			return nil, err
		}
		if last != nil {
			c.LastOK = *last
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
