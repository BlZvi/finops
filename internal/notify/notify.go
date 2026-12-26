// Package notify delivers events to Slack and generic webhooks.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/slack-go/slack"
)

// Event types.
const (
	SyncFailed       = "sync.failed"
	SyncStale        = "sync.stale"
	SyncRecovered    = "sync.recovered"
	BudgetThreshold  = "budget.threshold"
	AnomalyDetected  = "anomaly.detected"
	RuleApplied      = "rule.applied"
	RuleFailed       = "rule.failed"
	ReportWritten    = "report.written"
	AIAnswer         = "ai.answer"
	AllocationDigest = "allocation.digest"
)

// Event is a notification payload.
type Event struct {
	Type      string         `json:"type"`
	Severity  string         `json:"severity"`
	Cloud     string         `json:"cloud,omitempty"`
	AccountID string         `json:"account_id,omitempty"`
	Title     string         `json:"title"`
	Text      string         `json:"text"`
	Data      map[string]any `json:"data,omitempty"`
	Time      time.Time      `json:"time"`
}

// Channel kinds.
const (
	KindSlackWebhook = "slack_webhook"
	KindSlackBot     = "slack_bot"
	KindWebhook      = "webhook"
)

// Channel is a resolved (secret opened) destination.
type Channel struct {
	Name    string
	Kind    string
	Secret  string
	Channel string // slack_bot target channel
	URL     string // webhook endpoint
	Events  []string
}

// Notifier sends events to channels.
type Notifier struct {
	Channels []Channel
	Client   *http.Client
	Backoff  []time.Duration // delays before attempts 2 and 3
	// slackPost is overridable in tests.
	slackPost func(ctx context.Context, token, channel, title, text string) error
}

// New creates a Notifier with the default 1s/4s/16s backoff.
func New(chs []Channel) *Notifier {
	return &Notifier{Channels: chs, Client: &http.Client{Timeout: 15 * time.Second},
		Backoff: []time.Duration{time.Second, 4 * time.Second, 16 * time.Second}}
}

// Send delivers to every subscribed channel. Failures are logged, never returned.
func (n *Notifier) Send(ctx context.Context, ev Event) {
	if n == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	if ev.Severity == "" {
		ev.Severity = "info"
	}
	for _, c := range n.Channels {
		if len(c.Events) > 0 && !slices.Contains(c.Events, ev.Type) {
			continue
		}
		if err := n.deliver(ctx, c, ev); err != nil {
			log.Printf("notify: channel %s: %v", c.Name, err)
		}
	}
}

// SendTo delivers to one named channel regardless of subscription, returning the error.
func (n *Notifier) SendTo(ctx context.Context, name string, ev Event) error {
	for _, c := range n.Channels {
		if c.Name == name {
			if ev.Time.IsZero() {
				ev.Time = time.Now().UTC()
			}
			return n.deliver(ctx, c, ev)
		}
	}
	return fmt.Errorf("notification channel %q not found", name)
}

// Sign returns the X-Finops-Signature value for body.
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func (n *Notifier) deliver(ctx context.Context, c Channel, ev Event) error {
	var err error
	// 3 attempts: first immediately, then after Backoff[0], Backoff[1].
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			d := time.Second
			if attempt-1 < len(n.Backoff) {
				d = n.Backoff[attempt-1]
			}
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err = n.once(ctx, c, ev); err == nil {
			return nil
		}
	}
	return fmt.Errorf("giving up after 3 attempts: %w", err)
}

func (n *Notifier) post(ctx context.Context, url string, body []byte, hdr map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// escape stops text from becoming a Slack link or mention.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func blocks(ev Event) map[string]any {
	title := escape.Replace(ev.Title) // may contain cloud tag values
	head := fmt.Sprintf("*%s*", title)
	text := ev.Text
	textType := "mrkdwn"
	if ev.Type == AllocationDigest {
		textType = "plain_text" // owners are untrusted cloud tag values
	}
	if ev.Cloud != "" {
		text += fmt.Sprintf("\n_%s %s_", ev.Cloud, ev.AccountID)
	}
	return map[string]any{
		"text": title,
		"blocks": []any{
			map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": head}},
			map[string]any{"type": "section", "text": map[string]any{"type": textType, "text": text}},
			map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn",
				"text": fmt.Sprintf("%s · %s · %s", ev.Type, ev.Severity, ev.Time.Format(time.RFC3339))}}},
		},
	}
}

func (n *Notifier) once(ctx context.Context, c Channel, ev Event) error {
	switch c.Kind {
	case KindSlackWebhook:
		b, _ := json.Marshal(blocks(ev))
		return n.post(ctx, c.Secret, b, nil)
	case KindSlackBot:
		if n.slackPost != nil {
			return n.slackPost(ctx, c.Secret, c.Channel, ev.Title, ev.Text)
		}
		b := blocks(ev)["blocks"].([]any)
		var sb []slack.Block
		raw, _ := json.Marshal(map[string]any{"blocks": b})
		var msg slack.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			return err
		}
		sb = msg.Blocks.BlockSet
		_, _, err := slack.New(c.Secret).PostMessageContext(ctx, c.Channel,
			slack.MsgOptionText(ev.Title, true), slack.MsgOptionBlocks(sb...))
		return err
	case KindWebhook:
		body, _ := json.Marshal(ev)
		return n.post(ctx, c.URL, body, map[string]string{
			"X-Finops-Signature": Sign(c.Secret, body), "X-Finops-Event": ev.Type})
	}
	return fmt.Errorf("unknown channel kind %q", c.Kind)
}
