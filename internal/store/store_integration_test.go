//go:build integration

package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/secrets"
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
		if err := st.ReplaceCosts(ctx, "aws", "it-acct", day, rows, true); err != nil {
			t.Fatal(err)
		}
		if n := count(); n != 2 {
			t.Fatalf("run %d: rows=%d want 2", i, n)
		}
	}
	// restatement overwrites
	rows[0].Cost = 9
	if err := st.ReplaceCosts(ctx, "aws", "it-acct", day, rows, true); err != nil {
		t.Fatal(err)
	}
	var c float64
	_ = st.Pool.QueryRow(ctx, `SELECT cost::float8 FROM cost_daily WHERE account_id='it-acct' AND usage_type=''`).Scan(&c)
	if c != 9 {
		t.Fatalf("restated cost=%v", c)
	}
	_, _ = st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id='it-acct'`)
}

func TestRekeyAllIsAtomic(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	k := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	t.Setenv(secrets.KeyEnv, k(1))
	good, _ := secrets.Seal([]byte("good"))
	other, _ := secrets.Seal([]byte("other"))
	t.Setenv(secrets.KeyEnv, k(7))
	foreign, _ := secrets.Seal([]byte("foreign")) // sealed with a key we will not present
	t.Setenv(secrets.KeyEnv, k(1))

	clean := func() {
		_, _ = st.Pool.Exec(ctx, `DELETE FROM connections WHERE id LIKE 'it-rk-%'`)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM notification_channels WHERE id LIKE 'it-rk-%'`)
	}
	clean()
	defer clean()
	_, err = st.Pool.Exec(ctx, `INSERT INTO connections (id,cloud,name,method,mode,spec,secret) VALUES
		('it-rk-1','aws','it-rk-a','static_keys','read','{}',$1),('it-rk-2','aws','it-rk-b','static_keys','read','{}',$2)`, good, foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool.Exec(ctx, `INSERT INTO notification_channels (id,name,kind,secret) VALUES ('it-rk-3','it-rk-c','webhook',$1)`, other); err != nil {
		t.Fatal(err)
	}
	// one value cannot be opened -> nothing may change
	if _, err := st.RekeyAll(ctx, k(1), k(2)); err == nil {
		t.Fatal("rekey must fail when a secret cannot be opened")
	}
	var got string
	_ = st.Pool.QueryRow(ctx, `SELECT secret FROM connections WHERE id='it-rk-1'`).Scan(&got)
	if got != good {
		t.Fatal("failed rekey changed a row (not atomic)")
	}
	// remove the bad row; now it succeeds for all remaining secrets
	_, _ = st.Pool.Exec(ctx, `DELETE FROM connections WHERE id='it-rk-2'`)
	n, err := st.RekeyAll(ctx, k(1), k(2))
	if err != nil {
		t.Fatal(err)
	}
	if n < 2 {
		t.Fatalf("rekeyed %d, want at least 2", n)
	}
	t.Setenv(secrets.KeyEnv, k(2))
	var s1, s3 string
	_ = st.Pool.QueryRow(ctx, `SELECT secret FROM connections WHERE id='it-rk-1'`).Scan(&s1)
	_ = st.Pool.QueryRow(ctx, `SELECT secret FROM notification_channels WHERE id='it-rk-3'`).Scan(&s3)
	if p, err := secrets.Open(s1); err != nil || string(p) != "good" {
		t.Fatalf("connection after rekey: %q %v", p, err)
	}
	if p, err := secrets.Open(s3); err != nil || string(p) != "other" {
		t.Fatalf("channel after rekey: %q %v", p, err)
	}
}

// A run that skipped the billed tag passes must keep the existing tag rows (and ignore tag rows
// handed to it), while still replacing the untagged rows.
func TestReplaceCostsKeepsTagRowsWhenSkipped(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	full := []core.CostRow{
		{Day: day, Service: "EC2", Region: "us-east-1", Cost: 10, Currency: "USD"},
		{Day: day, Service: "EC2", UsageType: "tag:Team", Tags: map[string]string{"Team": "a"}, Cost: 10, Currency: "USD"},
	}
	defer st.Pool.Exec(ctx, `DELETE FROM cost_daily WHERE account_id='it-skip'`)
	if err := st.ReplaceCosts(ctx, "aws", "it-skip", day, full, true); err != nil {
		t.Fatal(err)
	}
	// untagged-only run with a restated total; a stray tag row in the input must be ignored
	light := []core.CostRow{
		{Day: day, Service: "EC2", Region: "us-east-1", Cost: 12, Currency: "USD"},
		{Day: day, Service: "EC2", UsageType: "tag:Team", Tags: map[string]string{"Team": "zzz"}, Cost: 99, Currency: "USD"},
	}
	if err := st.ReplaceCosts(ctx, "aws", "it-skip", day, light, false); err != nil {
		t.Fatal(err)
	}
	var total, tagged float64
	var tagVal string
	_ = st.Pool.QueryRow(ctx, `SELECT cost::float8 FROM cost_daily WHERE account_id='it-skip' AND usage_type=''`).Scan(&total)
	_ = st.Pool.QueryRow(ctx, `SELECT cost::float8, tags->>'Team' FROM cost_daily WHERE account_id='it-skip' AND usage_type='tag:Team'`).Scan(&tagged, &tagVal)
	if total != 12 {
		t.Fatalf("untagged row not replaced: %v", total)
	}
	if tagged != 10 || tagVal != "a" {
		t.Fatalf("tag row was touched by a run that skipped tags: cost=%v team=%q", tagged, tagVal)
	}
}
