package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebhookSignature(t *testing.T) {
	var gotSig, gotEvt string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig, gotEvt = r.Header.Get("X-Finops-Signature"), r.Header.Get("X-Finops-Event")
		body, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()
	n := New([]Channel{{Name: "w", Kind: KindWebhook, URL: srv.URL, Secret: "s3cret"}})
	if err := n.SendTo(context.Background(), "w", Event{Type: AIAnswer, Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if gotSig != Sign("s3cret", body) || gotEvt != AIAnswer {
		t.Fatalf("sig %q evt %q", gotSig, gotEvt)
	}
	var ev Event
	if json.Unmarshal(body, &ev) != nil || ev.Title != "t" {
		t.Fatal(string(body))
	}
}

func TestDigestUsesPlainText(t *testing.T) {
	b := blocks(Event{Type: AllocationDigest, Text: "<!channel>"})["blocks"].([]any)
	body := b[1].(map[string]any)["text"].(map[string]any)
	if body["type"] != "plain_text" || body["text"] != "<!channel>" {
		t.Fatal(body)
	}
}

func TestRetryThreeTimesOn500(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	n := New([]Channel{{Name: "w", Kind: KindWebhook, URL: srv.URL}})
	n.Backoff = []time.Duration{time.Millisecond, time.Millisecond}
	if err := n.SendTo(context.Background(), "w", Event{Type: SyncFailed}); err == nil {
		t.Fatal("expected error")
	}
	if calls != 3 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestEventFilter(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&calls, 1) }))
	defer srv.Close()
	n := New([]Channel{{Name: "w", Kind: KindWebhook, URL: srv.URL, Events: []string{RuleFailed}}})
	n.Send(context.Background(), Event{Type: RuleApplied})
	n.Send(context.Background(), Event{Type: RuleFailed})
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestTitleCannotMention(t *testing.T) {
	b, _ := json.Marshal(blocks(Event{Type: AnomalyDetected, Title: "Cost anomaly: <!channel>"}))
	if strings.Contains(string(b), "<!channel>") || !strings.Contains(string(b), `\u0026lt;!channel\u0026gt;`) {
		t.Fatal(string(b))
	}
}
