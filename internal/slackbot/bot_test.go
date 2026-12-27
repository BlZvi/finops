package slackbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/slack-go/slack"
)

const event = `{"type":"events_api","envelope_id":"%s","accepts_response_payload":false,"payload":{"type":"event_callback","event":
	{"type":"app_mention","user":"U1","text":"<@UBOT> ttl","ts":"1.1","channel":"%s"}}}`

type call struct {
	method string
	form   url.Values
}

// fakeSlack accepts one socket, sends the events and reports every API call and acknowledgement.
func fakeSlack(t *testing.T, events ...string) (slack.Option, chan call, chan string) {
	calls, acks := make(chan call, 10), make(chan string, 10)
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/api/apps.connections.open", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xapp-test" {
			t.Errorf("socket opened with the wrong token")
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"url":"ws%s/socket"}`, strings.TrimPrefix(srv.URL, "http"))
	})
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }} // the client sends api.slack.com
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello","num_connections":1}`))
		for _, e := range events {
			_ = c.WriteMessage(websocket.TextMessage, []byte(e))
		}
		for {
			_, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			var ack struct {
				ID string `json:"envelope_id"`
			}
			_ = json.Unmarshal(b, &ack)
			acks <- ack.ID
		}
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		calls <- call{strings.TrimPrefix(r.URL.Path, "/api/"), r.Form}
		_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C0000001","ts":"2.2"}`)
	})
	return slack.OptionAPIURL(srv.URL + "/api/"), calls, acks
}

func next[T any](t *testing.T, ch chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
		panic("unreachable")
	}
}

func TestAnswersMentionsOnlyInItsChannel(t *testing.T) {
	api, calls, acks := fakeSlack(t, fmt.Sprintf(event, "e1", "C9999999"), fmt.Sprintf(event, "e2", "C0000001"))
	loads := 0
	b, err := New("xoxb-test", "xapp-test", "C0000001", func(context.Context) (Data, error) {
		loads++
		c := costs()
		c.Lines[0].Owner = "<!channel>"
		return Data{Now: now, Costs: c}, nil
	}, api)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Listen(ctx) }()

	if c := next(t, calls); c.method != "chat.postEphemeral" || c.form.Get("channel") != "C9999999" || c.form.Get("blocks") != "" {
		t.Fatalf("another channel must get a refusal without data: %+v", c)
	}
	c := next(t, calls)
	if c.method != "chat.postMessage" || c.form.Get("channel") != "C0000001" || c.form.Get("thread_ts") != "1.1" {
		t.Fatalf("%+v", c)
	}
	var blocks []struct{ Text struct{ Type, Text string } }
	if err := json.Unmarshal([]byte(c.form.Get("blocks")), &blocks); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range blocks {
		if strings.Contains(x.Text.Text, "<!channel>") {
			found = true
			if x.Text.Type != "plain_text" {
				t.Error("tag values must not be markup")
			}
		}
	}
	if !found || strings.Contains(c.form.Get("text"), "<!channel>") {
		t.Errorf("tag value missing or in the fallback text: %+v", c.form)
	}
	if a, b := next(t, acks), next(t, acks); a != "e1" || b != "e2" {
		t.Errorf("acknowledged %s, %s", a, b)
	}
	cancel()
	_ = next(t, done)
	if loads != 1 {
		t.Errorf("loaded %d times", loads)
	}
}

func TestSendPostsReport(t *testing.T) {
	api, calls, _ := fakeSlack(t)
	b, err := New("xoxb-test", "", "C0000001", func(context.Context) (Data, error) { return Data{Now: now, Costs: costs()}, nil }, api)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := next(t, calls); c.form.Get("text") != "FinOps daily report, 2026-06-11" || !strings.Contains(c.form.Get("blocks"), "Expired but still billing") {
		t.Fatalf("%+v", c)
	}
	if _, err := New("xapp-swapped", "", "C0000001", nil); err == nil {
		t.Error("accepted an app token as bot token")
	}
}
