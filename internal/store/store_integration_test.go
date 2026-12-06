//go:build integration

package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Requires: docker compose -f deploy/docker-compose.yml up -d postgres
// Env: FINOPS_DATABASE_URL (owner), FINOPS_AI_DATABASE_URL (finops_ai login).
func TestRolesAndUpsert(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	ai, err := pgxpool.New(ctx, os.Getenv(AIDatabaseURLEnv))
	if err != nil {
		t.Fatal(err)
	}
	defer ai.Close()

	if _, err := ai.Exec(ctx, `SELECT * FROM connections`); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("finops_ai read connections: %v", err)
	}
	if _, err := ai.Exec(ctx, `SELECT * FROM notification_channels`); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("finops_ai read channels: %v", err)
	}
	if _, err := ai.Exec(ctx, `INSERT INTO accounts (cloud, account_id) VALUES ('aws','x')`); err == nil {
		t.Fatal("finops_ai INSERT succeeded")
	}
	if _, err := ai.Exec(ctx, `SELECT count(*) FROM cost_daily`); err != nil {
		t.Fatalf("finops_ai cannot read cost_daily: %v", err)
	}

	day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []core.CostRow{
		{Day: day, Service: "EC2", Region: "us-east-1", Cost: 1.5, Currency: "USD"},
		{Day: day, Service: "EC2", Region: "us-east-1", UsageType: "tag:Team", Tags: map[string]string{"Team": "a"}, Cost: 1.5, Currency: "USD"},
	}
	count := func() int {
		var n int
		if err := st.Pool.QueryRow(ctx, `SELECT count(*) FROM cost_daily WHERE cloud='aws' AND account_id='it-acct'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i := 0; i < 2; i++ {
		if err := st.ReplaceCosts(ctx, "aws", "it-acct", day, rows); err != nil {
			t.Fatal(err)
		}
		if n := count(); n != 2 {
			t.Fatalf("run %d: rows=%d want 2", i, n)
		}
	}
	// restatement overwrites
	rows[0].Cost = 9
	if err := st.ReplaceCosts(ctx, "aws", "it-acct", day, rows); err != nil {
		t.Fatal(err)
	}
	var c float64
	_ = st.Pool.QueryRow(ctx, `SELECT cost::float8 FROM cost_daily WHERE account_id='it-acct' AND usage_type=''`).Scan(&c)
	if c != 9 {
		t.Fatalf("restated cost=%v", c)
	}
	_, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id='it-acct'`)
}
