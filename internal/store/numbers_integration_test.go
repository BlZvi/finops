//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func openTest(t *testing.T) *Store {
	st, err := Open(context.Background())
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAnomaliesKeepUpdating(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	clean := func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM anomalies WHERE account_id='it-anom'`) }
	clean()
	defer clean()
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a := core.Anomaly{ID: "it-anom-1", Service: "EC2", StartDay: day, Impact: 10, Source: "aws"} // ongoing: no end
	fresh, err := st.SaveAnomalies(ctx, "aws", "it-anom", []core.Anomaly{a})
	if err != nil || len(fresh) != 1 {
		t.Fatal(fresh, err)
	}
	read := func() (end *time.Time, impact float64) {
		if err := st.Pool.QueryRow(ctx, `SELECT end_day, impact::float8 FROM anomalies WHERE id='it-anom-1'`).Scan(&end, &impact); err != nil {
			t.Fatal(err)
		}
		return
	}
	if end, _ := read(); end != nil {
		t.Fatalf("ongoing anomaly stored with end %v", end)
	}
	a.Impact, a.EndDay = 250, day.AddDate(0, 0, 2)
	if fresh, err = st.SaveAnomalies(ctx, "aws", "it-anom", []core.Anomaly{a}); err != nil || len(fresh) != 0 {
		t.Fatal("known anomaly reported as new", fresh, err)
	}
	if end, impact := read(); impact != 250 || end == nil || !end.Equal(a.EndDay) {
		t.Fatalf("not updated: %v %v", end, impact)
	}
}
