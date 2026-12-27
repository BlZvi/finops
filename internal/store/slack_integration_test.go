//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSlackNoticeLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	n := SlackNotice{ID: uuid.NewString(), Deadline: time.Now().Add(time.Hour), Subject: SlackSubject{
		Team: "T1234567", Recipient: "U1234567", Kind: "stop", Owner: "ann", Cloud: "aws", Account: "a", Resource: "i-123",
	}}
	defer func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM slack_notices WHERE id=$1`, n.ID) }()
	claim := func(want int) {
		t.Helper()
		got, err := st.ClaimSlackNotice(ctx, n)
		if err != nil || got != want {
			t.Fatalf("claim got %d, want %d: %v", got, want, err)
		}
	}
	claim(1)
	claim(0)
	if _, err := st.Pool.Exec(ctx, `UPDATE slack_notices SET retry_after=now()-interval '1 minute' WHERE id=$1`, n.ID); err != nil {
		t.Fatal(err)
	}
	claim(2)
	if err := st.MarkSlackSent(ctx, n.ID, 1, "D1234567", "1.2"); err == nil {
		t.Fatal("stale lease accepted")
	}
	if err := st.MarkSlackSent(ctx, n.ID, 2, "D1234567", "1.2"); err != nil {
		t.Fatal(err)
	}
	claim(0)
	got, err := st.SlackNotice(ctx, n.ID)
	if err != nil || got.Subject != n.Subject || got.SentAt == nil || got.Attempts != 2 {
		t.Fatalf("got %+v %v", got, err)
	}
	got.Actor, got.Decision = "U7654321", "approve_stop"
	if ok, err := st.DecideSlackNotice(ctx, got); ok || err != nil {
		t.Fatalf("foreign user got %t %v", ok, err)
	}
	got.Actor = n.Subject.Recipient
	for _, want := range []bool{true, false} {
		if ok, err := st.DecideSlackNotice(ctx, got); ok != want || err != nil {
			t.Fatalf("decision got %t %v", ok, err)
		}
	}
	got, err = st.SlackNotice(ctx, n.ID)
	if err != nil || got.DecidedAt == nil || got.Actor != n.Subject.Recipient || got.Decision != "approve_stop" {
		t.Fatalf("audit got %+v %v", got, err)
	}
}
