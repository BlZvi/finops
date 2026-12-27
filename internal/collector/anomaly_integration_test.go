//go:build integration

package collector

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Accounts billed by owner, project and TTL used to skip anomaly detection altogether.
func TestAllocationSpikeIsAnAnomaly(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const id = "it-alloc-spike"
	clean := func() {
		for _, table := range []string{"cost_daily", "anomalies", "accounts"} {
			_, _ = st.Pool.Exec(ctx, "DELETE FROM "+table+" WHERE account_id=$1", id)
		}
	}
	clean()
	defer clean()
	defer func() { _ = st.DeleteConnection(ctx, id) }()
	c, err := connect.ToStore(connect.Spec{Cloud: core.CloudAzure, Mode: "read", Method: "default", Worker: id, Name: id,
		Params: map[string]string{"billing_mode": core.AllocationUsage}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAccount(ctx, store.Account{Cloud: "azure", ID: id, ConnectionID: c.ID}, "read"); err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	p := &allocationStub{}
	for i := 1; i <= 16; i++ {
		day := today.AddDate(0, 0, -i)
		blue := 10.0
		if i == 2 { // billing data arrives late, so the day before yesterday counts too
			blue = 400
		}
		p.rows = append(p.rows, core.AllocationRow(day, "USD", blue, "dev", "blue", "30d"), core.AllocationRow(day, "USD", 500, "ops", "steady", "infinite"))
	}
	opts := Options{ForceSlow: true}
	opts.defaults()
	spec := connect.Spec{Params: map[string]string{"billing_mode": core.AllocationUsage}}
	if _, notes, err := syncAccount(ctx, st, spec, core.Account{ID: id, Cloud: core.CloudAzure}, p, today.AddDate(0, 0, -16), today, opts); err != nil || len(notes) > 0 {
		t.Fatal(err, notes)
	}
	var n int
	var service string
	var impact float64
	if err := st.Pool.QueryRow(ctx, `SELECT count(*), coalesce(max(service),''), coalesce(max(impact),0)::float8 FROM anomalies WHERE account_id=$1`, id).Scan(&n, &service, &impact); err != nil {
		t.Fatal(err)
	}
	if n != 1 || service != "blue (dev)" || impact != 390 {
		t.Fatalf("got %d anomalies, service %q, impact %.2f", n, service, impact)
	}
}
