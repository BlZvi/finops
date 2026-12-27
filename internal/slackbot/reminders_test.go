package slackbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/slack-go/slack"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func testRoute() Routing {
	return Routing{Team: "T1234567", Owners: map[string]string{"ann": "U1234567"}, Lead: 72 * time.Hour}
}

func TestReminderPhasesRequireFreshPositiveChargesAndExactOwner(t *testing.T) {
	r := testRoute()
	end := allocation.Midnight(now).Add(48 * time.Hour)
	g := allocation.Group{Cloud: "aws", Account: "a", Currency: "EUR", Owner: "ann", Project: "api", TTL: end.Format(time.RFC3339)}
	charge := func(day time.Time, cost float64) allocation.Charge {
		return allocation.Charge{Group: g, Day: day, Cost: cost}
	}
	previous := charge(end.Add(-24*time.Hour), 10)
	plan := func(at time.Time, cs ...allocation.Charge) []Reminder {
		return r.Reminders(Data{Now: at, Costs: allocation.Build(at, cs)})
	}
	yesterday := charge(allocation.Midnight(now).Add(-24*time.Hour), 10)
	first := plan(now, yesterday)
	if len(first) != 1 || first[0].Subject.Kind != "expiring" || !first[0].Deadline.Equal(end) {
		t.Fatalf("first reminder: %+v", first)
	}
	if p := plan(end.Add(-time.Minute), charge(end.Add(-48*time.Hour), 12)); len(p) != 1 || p[0].ID != first[0].ID {
		t.Fatal("rolling window changed notice key")
	}
	if p := plan(end, previous); len(p) != 0 {
		t.Fatalf("pre-expiry charge presented as ongoing bill: %+v", p)
	}
	atExpiry := Data{Now: end, Costs: allocation.Build(end, []allocation.Charge{previous})}
	if strings.Contains(forecast(atExpiry, "", 5), "Expired but still billing") {
		t.Fatal("report treated an earlier charge as evidence of continued billing")
	}
	after := end.Add(24 * time.Hour)
	if p := plan(after, previous, charge(end, -1)); len(p) != 0 {
		t.Fatalf("credit triggered reminder: %+v", p)
	}
	paid := charge(end, 2)
	p := plan(after, previous, paid)
	if len(p) != 1 || p[0].ID == first[0].ID || p[0].Subject.Kind != "billed_after_expiry" || !strings.Contains(p[0].Text(), "2.00 EUR") {
		t.Fatalf("missing post-expiry bill: %+v", p)
	}
	if len(plan(after.Add(48*time.Hour), paid)) != 0 {
		t.Fatal("stale charges triggered reminder")
	}
	usd, other, unmapped := paid, paid, paid
	usd.Currency = "USD"
	other.Account = "b"
	unmapped.Owner = "ANN"
	p = plan(after, paid, usd, other, unmapped)
	if len(p) != 3 || p[0].ID == p[1].ID || p[0].ID == p[2].ID || p[1].ID == p[2].ID {
		t.Fatalf("crossed recipient/account/currency scope: %+v", p)
	}
	for _, ttl := range []string{"", "infinite", "oops", "2099-01-01"} {
		yesterday.TTL = ttl
		if len(plan(now, yesterday)) > 0 {
			t.Errorf("unexpected notice for %q", ttl)
		}
	}
}

func testInventory() fleet.Snapshot {
	return fleet.Snapshot{AsOf: now.Add(-time.Minute), Source: "test inventory", Resources: []fleet.Resource{{
		ID: "aws/a/us-east-1/instance/i-1", Account: "a", Cloud: "aws", Kind: "VM", State: "running", Hourly: fleet.USD(0.5),
		Tags: map[string]string{"owner": "ann", "environment": "dev", "protected": "false", "on_expiry": "stop", "ttl": "2026-06-10"},
	}}}
}

func TestInventoryEligibleStopAndTagReview(t *testing.T) {
	snap := testInventory()
	id := snap.Resources[0].ID
	r := testRoute()
	n, err := r.StopRequest(now, snap, id)
	if err != nil || n.Subject.Resource != id || !n.Deadline.Equal(snap.AsOf.Add(15*time.Minute)) || n.Subject.Snapshot == "" {
		t.Fatalf("%+v %v", n, err)
	}
	p, err := r.InventoryReminders(now, snap, insights.Policy{})
	if err != nil || len(p) != 2 || p[0].Subject.Kind != "tags" || !strings.Contains(p[0].Text(), "Missing project") || p[1].Subject.Kind != "waste" {
		t.Fatalf("%+v %v", p, err)
	}
	for _, change := range []func(*fleet.Snapshot){
		func(s *fleet.Snapshot) { s.Demo = true },
		func(s *fleet.Snapshot) { s.AsOf = now.Add(-15 * time.Minute) },
		func(s *fleet.Snapshot) { s.AsOf = now.Add(time.Minute) },
		func(s *fleet.Snapshot) { s.Resources[0].Tags["environment"] = "production" },
		func(s *fleet.Snapshot) { s.Resources[0].Tags["protected"] = "true" },
		func(s *fleet.Snapshot) { s.Resources[0].Tags["owner"] = "bob" },
		func(s *fleet.Snapshot) { s.Resources[0].Tags["uc_owner"] = "bob" },
		func(s *fleet.Snapshot) { s.Resources[0].Managed = true },
	} {
		bad := testInventory()
		change(&bad)
		if _, err := r.StopRequest(now, bad, id); err == nil {
			t.Fatalf("unsafe approval allowed %+v", bad)
		}
	}
	delete(snap.Resources[0].Tags, "owner")
	snap.Resources[0].Defaults = map[string]string{"owner": "ann"}
	if p, err := r.InventoryReminders(now, snap, insights.Policy{}); err != nil || len(p) > 0 {
		t.Fatal("DM to inherited owner")
	}
}

type memoryJournal struct {
	n                   store.SlackNotice
	attempts, decisions int
}

func (j *memoryJournal) ClaimSlackNotice(_ context.Context, n store.SlackNotice) (int, error) {
	if j.n.SentAt != nil {
		return 0, nil
	}
	j.n = n
	j.attempts++
	return j.attempts, nil
}
func (j *memoryJournal) MarkSlackSent(_ context.Context, id string, attempt int, ch, ts string) error {
	if id != j.n.ID || attempt != j.attempts {
		return errors.New("bad attempt")
	}
	j.n.Channel, j.n.MessageTS, j.n.SentAt = ch, ts, &now
	return nil
}
func (j *memoryJournal) SlackNotice(_ context.Context, id string) (store.SlackNotice, error) {
	if j.n.ID != id {
		return store.SlackNotice{}, store.ErrNotFound
	}
	return j.n, nil
}
func (j *memoryJournal) DecideSlackNotice(_ context.Context, n store.SlackNotice) (bool, error) {
	j.n = n
	j.decisions++
	return true, nil
}

func TestDeliveryRetryThenSuppress(t *testing.T) {
	var posts atomic.Int32
	r := testRoute()
	notes := r.Reminders(Data{Now: now, Costs: costs()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/auth.test":
			_, _ = fmt.Fprint(w, `{"ok":true,"team_id":"T1234567"}`)
		case "/api/conversations.open":
			if req.FormValue("users") != "U1234567" {
				t.Error("recipient mismatch")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1234567"}}`)
		case "/api/chat.postMessage":
			if req.FormValue("channel") != "D1234567" || !strings.Contains(req.FormValue("blocks"), "extend_24h") {
				t.Error("expected DM with action")
			}
			if posts.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"ok":false,"error":"unavailable"}`)
			} else {
				_, _ = fmt.Fprint(w, `{"ok":true,"channel":"D1234567","ts":"1.2"}`)
			}
		default:
			t.Errorf("unexpected Slack call %s", req.URL.Path)
		}
	}))
	defer srv.Close()
	j := &memoryJournal{}
	b, err := New("xoxb-test", "xapp-test", "C1234567", nil, slack.OptionAPIURL(srv.URL+"/api/"))
	if err != nil {
		t.Fatal(err)
	}
	b.Route, b.Journal = r, j
	for i, want := range []int{0, 1, 0} {
		n, err := b.SendReminders(context.Background(), notes)
		if (err != nil) != (i == 0) || n != want {
			t.Fatalf("attempt %d sent %d err %v", i, n, err)
		}
	}
	if j.attempts != 2 || posts.Load() != 2 || j.n.MessageTS != "1.2" {
		t.Fatalf("journal %+v", j)
	}
}

func callback(n store.SlackNotice) string {
	id, _ := actionFor(n.Subject.Kind)
	return fmt.Sprintf(`{"type":"block_actions","team":{"id":"T1234567"},"user":{"id":"U1234567"},
		"channel":{"id":"D1234567"},"container":{"type":"message","channel_id":"D1234567","message_ts":"1.2"},
		"actions":[{"type":"button","block_id":"owner","action_id":"%s","value":"%s"}]}`, id, n.ID)
}

func TestOwnerDecisionBoundToActorMessageKindAndDeadline(t *testing.T) {
	r := testRoute()
	stop, err := r.StopRequest(now, testInventory(), testInventory().Resources[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	saving := store.Saving{Finding: core.Finding{Owner: "ann", ResourceID: "vol-1"}, ID: 1, Status: "open", LastSeen: now}
	p := r.Reminders(Data{Now: now, Costs: costs(), Savings: []store.Saving{saving}})
	if len(p) != 2 {
		t.Fatalf("missing reminders: %+v", p)
	}
	for _, n := range append(p, stop) {
		n.SentAt, n.Channel, n.MessageTS = &now, "D1234567", "1.2"
		j := &memoryJournal{n: n.SlackNotice}
		b := &Bot{Route: r, Journal: j}
		try := func(at time.Time, edit func(*slack.InteractionCallback)) {
			var c slack.InteractionCallback
			if err := json.Unmarshal([]byte(callback(n.SlackNotice)), &c); err != nil {
				t.Fatal(err)
			}
			if edit != nil {
				edit(&c)
			}
			if _, err := b.decide(context.Background(), c, at); err != nil {
				t.Fatal(err)
			}
		}
		try(now, func(c *slack.InteractionCallback) { c.User.ID = "U7654321" })
		try(now, func(c *slack.InteractionCallback) { c.Team.ID = "T7654321" })
		try(now, func(c *slack.InteractionCallback) { c.Container.MessageTs = "3.4" })
		try(now, func(c *slack.InteractionCallback) { c.Channel.ID = "C1234567" })
		try(now, func(c *slack.InteractionCallback) { c.ActionCallback.BlockActions[0].ActionID = "unknown" })
		try(n.Deadline, nil)
		b.Route.Owners["ann"] = "U7654321"
		try(now, nil)
		b.Route.Owners["ann"] = "U1234567"
		if j.decisions != 0 {
			t.Fatalf("unauthorized action: %+v", j.n)
		}
		try(now, nil)
		try(now, nil)
		want, _ := actionFor(n.Subject.Kind)
		if j.decisions != 1 || j.n.Actor != "U1234567" || j.n.Decision != want {
			t.Fatalf("bad receipt: %+v", j)
		}
		if want == "extend_24h" && (j.n.ProposedExpiry == nil || !j.n.ProposedExpiry.Equal(now.Add(24*time.Hour))) {
			t.Fatalf("wrong proposed expiry: %+v", j.n)
		}
	}
}

func TestSocketOwnerAction(t *testing.T) {
	r := testRoute()
	n := r.Reminders(Data{Now: now, Costs: costs()})[0].SlackNotice
	n.SentAt, n.Channel, n.MessageTS = &now, "D1234567", "1.2"
	n.Deadline = time.Now().Add(time.Minute)
	api, calls, acks := fakeSlack(t, fmt.Sprintf(`{"type":"interactive","envelope_id":"interactive-test","payload":%s}`, callback(n)))
	b, err := New("xoxb-test", "xapp-test", "C1234567", nil, api)
	if err != nil {
		t.Fatal(err)
	}
	b.Route, b.Journal = r, &memoryJournal{n: n}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Listen(ctx) }()
	defer func() { cancel(); _ = next(t, done) }()
	if id := next(t, acks); id != "interactive-test" {
		t.Errorf("ack %s", id)
	}
	if call := next(t, calls); call.method != "chat.postEphemeral" || !strings.Contains(call.form.Get("text"), "Extension requested") {
		t.Errorf("receipt: %+v", call)
	}
}
