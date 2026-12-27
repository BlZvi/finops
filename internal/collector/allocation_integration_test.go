//go:build integration

package collector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

type allocationStub struct {
	core.CloudProvider
	rows  []core.CostRow
	err   error
	calls int
	from  time.Time
}

func (p *allocationStub) CollectAllocations(_ context.Context, _ string, from, _ time.Time, _ core.AllocationKeys) ([]core.CostRow, error) {
	p.calls++
	p.from = from
	return p.rows, p.err
}

func TestAllocationRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const id = "it-alloc-ttl"
	cleanup := func() {
		_, _ = st.Pool.Exec(ctx, "DELETE FROM cost_daily WHERE account_id=$1", id)
		_, _ = st.Pool.Exec(ctx, "DELETE FROM accounts WHERE account_id=$1", id)
		_ = st.DeleteConnection(ctx, id)
	}
	cleanup()
	defer cleanup()
	params := map[string]string{"billing_mode": "allocation"}
	c, err := connect.ToStore(connect.Spec{Cloud: core.CloudAWS, Mode: "read", Method: "gcp_federation", Worker: id, Name: id, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAccount(ctx, store.Account{ID: id, Cloud: "aws", ConnectionID: c.ID}, "read"); err != nil {
		t.Fatal(err)
	}
	legacy, err := connect.ToStore(connect.Spec{Cloud: core.CloudAWS, Mode: "read", Method: "default_chain", Worker: id, Name: id + "-legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertConnection(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	defer st.DeleteConnection(ctx, legacy.Name)
	if err := st.UpsertAccount(ctx, store.Account{ID: id, Cloud: "aws", ConnectionID: legacy.ID}, "read"); err == nil {
		t.Fatal("legacy reader took over allocation account")
	}
	today := allocation.Midnight(time.Now())
	first := today.AddDate(0, 0, -8)
	yesterday := today.AddDate(0, 0, -1)
	row := func(d time.Time, c string, cost float64) core.CostRow {
		return core.AllocationRow(d, c, cost, "dev", "blue", "10d")
	}
	p := &allocationStub{rows: []core.CostRow{row(first, "USD", 99), row(yesterday, "USD", 500)}}
	sync := func(days int, force bool) error {
		_, _, err := syncAccount(ctx, st, connect.Spec{Params: params}, core.Account{Cloud: core.CloudAWS, ID: id}, p, today.AddDate(0, 0, -days), today, Options{SlowInterval: time.Hour, ForceSlow: force})
		return err
	}
	if _, _, err := syncAccount(ctx, st, connect.Spec{Params: params}, core.Account{Cloud: core.CloudAWS, ID: id}, p, today.AddDate(0, 0, -7), today, Options{InitialBillingDays: 30}); err != nil || !p.from.Equal(today.AddDate(0, 0, -30)) {
		t.Fatal("incorrect first billing window", p.from, err)
	}
	p.rows = []core.CostRow{row(yesterday, "USD", 15), row(yesterday, "USD", 55), row(yesterday, "EUR", 30)}
	p.rows[0].Service, p.rows[1].Service = "EC2", "S3"
	if _, _, err := syncAccount(ctx, st, connect.Spec{Params: params}, core.Account{Cloud: core.CloudAWS, ID: id}, p, today.AddDate(0, 0, -7), today, Options{InitialBillingDays: 30}); err != nil || !p.from.Equal(today.AddDate(0, 0, -7)) {
		t.Fatal("initial backfill repeated", p.from, err)
	}
	if err := sync(7, true); err != nil {
		t.Fatal(err)
	}
	if err := sync(7, false); err != nil || p.calls != 3 {
		t.Fatal("slow pass not gated", err, p.calls)
	}
	p.err = errors.New("provider unavailable")
	if err := sync(7, true); err == nil {
		t.Fatal("lost error")
	}
	r, err := allocation.Load(ctx, st, id, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Lines) != 2 || len(r.Sources) != 1 {
		t.Fatal(r)
	}
	usd, eur := r.Lines[0], r.Lines[1]
	if usd.Services["EC2"] != 15 || usd.Services["S3"] != 55 {
		t.Fatalf("service breakdown: %+v", usd.Services)
	}
	if usd.Actual != 70 || usd.Currency != "USD" || usd.First != first.Format(time.DateOnly) || *usd.Remaining != 20 || eur.Currency != "EUR" || *eur.Remaining != 270 {
		t.Fatal(r)
	}
	period, err := allocation.HistoryPeriod(today, "7d", "")
	if err != nil {
		t.Fatal(err)
	}
	h, err := allocation.LoadHistory(ctx, st, id, today, period)
	if err != nil || len(h.Lines) != 4 || len(h.Sources) != 1 {
		t.Fatalf("history: %+v, err: %v", h, err)
	}
	if h.Lines[1].Currency != "USD" || h.Lines[1].Daily[first.Format(time.DateOnly)] != 99 ||
		h.Lines[2].Service != "EC2" || h.Lines[2].Daily[yesterday.Format(time.DateOnly)] != 15 ||
		h.Lines[3].Service != "S3" || h.Lines[3].Daily[yesterday.Format(time.DateOnly)] != 55 ||
		h.Lines[0].Daily[yesterday.Format(time.DateOnly)] != 30 {
		t.Fatalf("history includes missing or double-counted amounts: %+v", h.Lines)
	}
	other, err := allocation.LoadHistory(ctx, st, id+"-other", today, period)
	if err != nil || len(other.Lines) != 0 || len(other.Sources) != 0 {
		t.Fatalf("history escaped worker scope: %+v, err: %v", other, err)
	}
	now := today.Add(12 * time.Hour)
	periods, err := allocation.Horizons(now, []string{"6h", "1w"})
	if err != nil {
		t.Fatal(err)
	}
	estimate := allocation.Project(now, periods, allocation.BillingRates(now, r))
	// The USD group expires in 36 hours. The EUR group runs all week.
	if estimate.Lines[0].Costs[0] != 2.5 || estimate.Lines[0].Costs[1] != 15 || estimate.Lines[1].Costs[1] != 210 {
		t.Fatal(estimate)
	}
}
