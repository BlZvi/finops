package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/BlZvi/finops-dashboard/internal/secrets"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

type chanConfig struct {
	Channel string `json:"channel,omitempty"`
	URL     string `json:"url,omitempty"`
}

// ResolveSecret expands env:VAR or file:/path; literals are rejected.
func ResolveSecret(ref string) (string, error) {
	switch {
	case strings.HasPrefix(ref, "env:"):
		v := os.Getenv(strings.TrimPrefix(ref, "env:"))
		if v == "" {
			return "", fmt.Errorf("env %s is empty", strings.TrimPrefix(ref, "env:"))
		}
		return v, nil
	case strings.HasPrefix(ref, "file:"):
		b, err := os.ReadFile(strings.TrimPrefix(ref, "file:"))
		return strings.TrimSpace(string(b)), err
	}
	return "", fmt.Errorf("secret values must use the env: or file: prefix")
}

// Add stores a channel with its secret sealed.
func Add(ctx context.Context, st *store.Store, name, kind string, events []string, secretRef, channel, url string) error {
	switch kind {
	case KindSlackWebhook, KindSlackBot, KindWebhook:
	default:
		return fmt.Errorf("invalid kind %q (slack_webhook|slack_bot|webhook)", kind)
	}
	sec, err := ResolveSecret(secretRef)
	if err != nil {
		return err
	}
	if kind == KindSlackBot && channel == "" {
		return fmt.Errorf("slack_bot requires --channel")
	}
	if kind == KindWebhook && url == "" {
		return fmt.Errorf("webhook requires --url")
	}
	sealed, err := secrets.Seal([]byte(sec))
	if err != nil {
		return err
	}
	cfg, _ := json.Marshal(chanConfig{Channel: channel, URL: url})
	return st.UpsertChannel(ctx, store.Channel{ID: uuid.NewString(), Name: name, Kind: kind, Secret: sealed, Config: cfg, Events: events})
}

// Load builds a Notifier from stored channels.
func Load(ctx context.Context, st *store.Store) (*Notifier, error) {
	rows, err := st.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	var chs []Channel
	for _, r := range rows {
		var cc chanConfig
		_ = json.Unmarshal(r.Config, &cc)
		ch := Channel{Name: r.Name, Kind: r.Kind, Channel: cc.Channel, URL: cc.URL, Events: r.Events}
		if r.Secret != "" {
			b, err := secrets.Open(r.Secret)
			if err != nil {
				return nil, fmt.Errorf("channel %s: %w", r.Name, err)
			}
			ch.Secret = string(b)
		}
		chs = append(chs, ch)
	}
	return New(chs), nil
}
