//go:build integration

package collector

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func TestStaleAlertFiresOnceAndRecovers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_, _ = st.Pool.Exec(ctx, `DELETE FROM sync_runs WHERE connection_id LIKE 'it-st-%'`)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM connections WHERE id LIKE 'it-st-%'`)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM settings WHERE key LIKE 'stale:it-st-%'`)
	}
	clean()
	defer clean()
	// created long ago, never synced successfully
	_, err = st.Pool.Exec(ctx, `INSERT INTO connections (id,cloud,name,method,mode,spec,created_at,worker) VALUES
		('it-st-a','aws','it-stale-a','default_chain','read','{}', now() - interval '3 days', NULL),
		('it-st-b','aws','it-stale-b','default_chain','read','{}', now() - interval '3 days', 'eu'),
		('it-st-c','aws','it-fresh-c','default_chain','read','{}', now() - interval '3 days', NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	// c has a recent success; a only failures (must still count as stale)
	_, _ = st.Pool.Exec(ctx, `INSERT INTO sync_runs (connection_id, started_at, finished_at, status) VALUES
		('it-st-c', now(), now(), 'ok'), ('it-st-a', now(), now(), 'error')`)

	// capture events through a webhook-less notifier: use a real channel pointed at a local server
	got := captureEvents(t)
	n := notify.New([]notify.Channel{{Name: "t", Kind: notify.KindWebhook, URL: got.url}})
	n.Backoff = []time.Duration{time.Millisecond, time.Millisecond}

	all, err := CheckStale(ctx, st, n, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range all {
		names[c.Name] = true
	}
	if !names["it-stale-a"] || !names["it-stale-b"] || names["it-fresh-c"] {
		t.Fatalf("stale set wrong: %v", names)
	}
	if n1 := got.count(notify.SyncStale); n1 != 2 {
		t.Fatalf("first check sent %d stale alerts, want 2", n1)
	}
	// second check: still stale, must not alert again
	if _, err := CheckStale(ctx, st, n, time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	if n2 := got.count(notify.SyncStale); n2 != 2 {
		t.Fatalf("repeat check re-alerted: %d", n2)
	}
	// a worker only sees its own connections
	eu := "eu"
	own, err := st.StaleConnections(ctx, time.Now().Add(-time.Hour), &eu)
	if err != nil || len(own) != 1 || own[0].Name != "it-stale-b" {
		t.Fatalf("worker scope: %v %v", own, err)
	}
	// recovery: a succeeds
	_, _ = st.Pool.Exec(ctx, `INSERT INTO sync_runs (connection_id, started_at, finished_at, status) VALUES ('it-st-a', now(), now(), 'partial')`)
	if _, err := CheckStale(ctx, st, n, time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	if r := got.count(notify.SyncRecovered); r != 1 {
		t.Fatalf("recovered alerts=%d want 1", r)
	}
	// and a later relapse alerts again
	_, _ = st.Pool.Exec(ctx, `DELETE FROM sync_runs WHERE connection_id='it-st-a'`)
	if _, err := CheckStale(ctx, st, n, time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	if n3 := got.count(notify.SyncStale); n3 != 3 {
		t.Fatalf("relapse alerts=%d want 3", n3)
	}
}
