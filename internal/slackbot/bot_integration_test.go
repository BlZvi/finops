//go:build integration

package slackbot

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

func TestScheduledReportIsSentOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	_ = st.DeleteSetting(ctx, lastReport)
	defer func() { _ = st.DeleteSetting(ctx, lastReport) }()
	api, calls, _ := fakeSlack(t)
	b, err := New("xoxb-test", "", "C0000001", func(ctx context.Context) (Data, error) { return Load(ctx, st, time.Now()) }, api)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // two instances on the same schedule
		if err := b.SendScheduled(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 1 {
		t.Fatalf("sent %d reports", len(calls))
	}
}
