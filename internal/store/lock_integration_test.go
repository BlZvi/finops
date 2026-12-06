//go:build integration

package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestAdvisoryLockExcludesSecondSession(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()

	unlock1, ok, err := st.TryLock(ctx, "it:lock")
	if err != nil || !ok {
		t.Fatalf("first lock: ok=%v err=%v", ok, err)
	}
	if _, ok2, err := st.TryLock(ctx, "it:lock"); err != nil || ok2 {
		t.Fatalf("second lock must fail while held: ok=%v err=%v", ok2, err)
	}
	unlockOther, ok3, err := st.TryLock(ctx, "it:other")
	if err != nil || !ok3 {
		t.Fatalf("different key must succeed: ok=%v err=%v", ok3, err)
	}
	unlockOther()
	unlock1()
	unlock2, ok4, err := st.TryLock(ctx, "it:lock")
	if err != nil || !ok4 {
		t.Fatalf("lock must be free after unlock: ok=%v err=%v", ok4, err)
	}
	unlock2()
}

func TestConnectionWorkerRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	defer st.DeleteConnection(ctx, "it-worker-conn")
	c := Connection{ID: "it-w1", Cloud: "aws", Name: "it-worker-conn", Method: "default_chain", Mode: "read",
		Spec: []byte(`{}`), Worker: "eu", Enabled: true}
	if err := st.UpsertConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetConnection(ctx, "it-worker-conn")
	if err != nil || got.Worker != "eu" {
		t.Fatalf("%+v %v", got, err)
	}
	c.Worker = ""
	if err := st.UpsertConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.GetConnection(ctx, "it-worker-conn"); got.Worker != "" {
		t.Fatalf("worker not cleared: %q", got.Worker)
	}
}

// Held locks must not consume the work pool: with a 2-connection work pool, holding more
// locks than that must still leave queries runnable (otherwise a sync would deadlock).
func TestLocksDoNotStarveWorkPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := os.Getenv(DatabaseURLEnv)
	if url == "" {
		t.Skip("no database")
	}
	t.Setenv(DatabaseURLEnv, url+"&pool_max_conns=2")
	st, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var unlocks []func()
	for i := 0; i < 6; i++ {
		u, ok, err := st.TryLock(ctx, fmt.Sprintf("it:starve:%d", i))
		if err != nil || !ok {
			t.Fatalf("lock %d: ok=%v err=%v", i, ok, err)
		}
		unlocks = append(unlocks, u)
	}
	for i := 0; i < 4; i++ { // more queries than work-pool connections
		var n int
		if err := st.Pool.QueryRow(ctx, `SELECT 1`).Scan(&n); err != nil {
			t.Fatalf("query with 6 locks held: %v", err)
		}
	}
	for _, u := range unlocks {
		u()
	}
}
