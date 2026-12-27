package slackbot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/slack-go/slack/slackevents"

	"github.com/BlZvi/finops-dashboard/internal/ai"
)

type testModel struct {
	t     *testing.T
	turns int
}

func (m *testModel) Name() string { return "fake" }
func (m *testModel) Chat(_ context.Context, msgs []ai.Message, tools []ai.Tool) (ai.Reply, error) {
	m.turns++
	if len(tools) != 1 || tools[0].Name != "cost_summary" || !strings.Contains(msgs[0].Text, "2026-06-11") {
		m.t.Fatalf("unsafe tools or missing date: %+v", tools)
	}
	if m.turns == 1 {
		return ai.Reply{ToolCalls: []ai.ToolCall{{Name: "run_sql", ID: "1"}, {Name: "cost_summary", ID: "2", Args: json.RawMessage(`{"group_by":"service"}`)}}}, nil
	}
	if !strings.Contains(msgs[3].Text, "only cost_summary") || !strings.Contains(msgs[4].Text, "EUR") {
		m.t.Fatalf("unexpected messages: %+v", msgs)
	}
	return ai.Reply{Text: "1 EUR"}, nil
}

type testExecutor struct{ called []string }

func (e *testExecutor) Tools() []ai.Tool { return []ai.Tool{{Name: "run_sql"}, {Name: "cost_summary"}} }
func (e *testExecutor) Call(_ context.Context, name string, _ json.RawMessage) (string, error) {
	e.called = append(e.called, name)
	return "1 EUR", nil
}

func TestModelHasOnlyParameterizedCostTool(t *testing.T) {
	ex := &testExecutor{}
	got, err := AskCosts(context.Background(), &testModel{t: t}, ex, now, "why did AWS go up this week?")
	if err != nil || got != "1 EUR" || len(ex.called) != 1 || ex.called[0] != "cost_summary" {
		t.Fatalf("result %s %v tools %+v", got, err, ex.called)
	}
}

func TestQuestionAuthorizationAndPrivateReply(t *testing.T) {
	api, calls, _ := fakeSlack(t)
	b, err := New("xoxb-test", "xapp-test", "C1234567", func(context.Context) (Data, error) { return Data{Now: now}, nil }, api)
	if err != nil {
		t.Fatal(err)
	}
	b.Route = testRoute()
	b.AIUsers = []string{"U1234567"}
	e := slackevents.EventsAPIEvent{TeamID: b.Route.Team}
	m := slackevents.AppMentionEvent{User: "U1234567", Channel: b.Channel, Text: "<@UBOT> why did AWS go up this week?"}
	ask := func() call {
		b.answer(context.Background(), e, &m)
		return next(t, calls)
	}
	if c := ask(); c.method != "chat.postMessage" || !strings.Contains(c.form.Get("blocks"), "Commands") {
		t.Fatal("AI should default off")
	}
	n := 0
	b.Ask = func(_ context.Context, text string) (string, error) {
		n++
		if text != "why did AWS go up this week?" {
			t.Errorf("unexpected text %s", text)
		}
		return "Compute <!channel>", nil
	}
	m.User = "U7654321"
	ask()
	m.User = "U1234567"
	e.IsExtSharedChannel = true
	ask()
	e.IsExtSharedChannel = false
	e.TeamID = "T7654321"
	ask()
	e.TeamID = b.Route.Team
	m.Channel = "C9999999"
	ask()
	m.Channel = b.Channel
	if n != 0 {
		t.Fatal("unauthorized request reached the model")
	}
	c := ask()
	if n != 1 || c.method != "chat.postEphemeral" || c.form.Get("user") != m.User || !strings.Contains(c.form.Get("blocks"), "plain_text") || strings.Contains(c.form.Get("text"), "<!channel>") {
		t.Fatalf("bad private response: %+v", c)
	}
	b.Ask = func(context.Context, string) (string, error) { return "", errors.New("sensitive provider error") }
	c = ask()
	if strings.Contains(c.form.Get("blocks"), "sensitive") || !strings.Contains(c.form.Get("blocks"), "Unable to answer") {
		t.Fatal("unsafe failure message")
	}
}
