package slackbot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Bot posts the report to one channel and answers mentions there, and only there: whoever may
// read the channel may read the costs.
type Bot struct {
	Channel string // channel ID
	Load    func(context.Context) (Data, error)
	api     *slack.Client
	retry   time.Duration
}

// New checks the tokens' kinds. appToken may be empty for a bot that only posts.
func New(botToken, appToken, channel string, load func(context.Context) (Data, error), opts ...slack.Option) (*Bot, error) {
	if !strings.HasPrefix(botToken, "xoxb-") {
		return nil, errors.New("slack_bot.bot_token must be a bot token (xoxb-...)")
	}
	if appToken != "" && !strings.HasPrefix(appToken, "xapp-") {
		return nil, errors.New("slack_bot.app_token must be an app-level token (xapp-...)")
	}
	return &Bot{Channel: channel, Load: load, retry: 5 * time.Second,
		api: slack.New(botToken, append(opts, slack.OptionAppLevelToken(appToken))...)}, nil
}

// Send posts the daily report.
func (b *Bot) Send(ctx context.Context) error {
	d, err := b.Load(ctx)
	if err != nil {
		return err
	}
	title := "FinOps daily report, " + d.Now.Format(time.DateOnly)
	for attempt := 1; ; attempt++ {
		_, _, err = b.api.PostMessageContext(ctx, b.Channel, message(title, Report(d))...)
		if err == nil || attempt == 3 {
			return err
		}
		select {
		case <-time.After(b.retry):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

const lastReport = "slack_report"

// SendScheduled posts the report unless another instance just did.
func (b *Bot) SendScheduled(ctx context.Context, st *store.Store) error {
	unlock, ok, err := st.TryLock(ctx, lastReport)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	last, err := st.GetSetting(ctx, lastReport)
	if err != nil {
		return err
	}
	if t, err := time.Parse(time.RFC3339, last); err == nil && time.Since(t) < 30*time.Minute {
		return nil
	}
	if err := b.Send(ctx); err != nil {
		return err
	}
	return st.SetSetting(ctx, lastReport, time.Now().UTC().Format(time.RFC3339))
}

// Listen answers mentions over Socket Mode until ctx ends. The library reconnects by itself.
func (b *Bot) Listen(ctx context.Context) error {
	client := socketmode.New(b.api)
	done := make(chan error, 1)
	go func() { done <- client.RunContext(ctx) }()
	for {
		select {
		case err := <-done:
			return err
		case ev := <-client.Events:
			switch ev.Type {
			case socketmode.EventTypeConnected:
				log.Print("slack: connected")
			case socketmode.EventTypeConnectionError:
				if e, ok := ev.Data.(*slack.ConnectionErrorEvent); ok {
					log.Printf("slack: connection failed, retrying: %v", e.ErrorObj)
				}
			case socketmode.EventTypeEventsAPI:
				if ev.Request != nil {
					if err := client.Ack(*ev.Request); err != nil { // Slack resends what is not acknowledged within 3 seconds
						log.Printf("slack: acknowledge: %v", err)
					}
				}
				if e, ok := ev.Data.(slackevents.EventsAPIEvent); ok {
					if m, ok := e.InnerEvent.Data.(*slackevents.AppMentionEvent); ok {
						b.answer(ctx, m)
					}
				}
			}
		}
	}
}

var mention = regexp.MustCompile(`<@[^>]*>`)

func (b *Bot) answer(ctx context.Context, m *slackevents.AppMentionEvent) {
	if m.BotID != "" || m.User == "" || m.Edited != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if m.Channel != b.Channel {
		_, err := b.api.PostEphemeralContext(ctx, m.Channel, m.User, slack.MsgOptionText(fmt.Sprintf("I only answer in <#%s>.", b.Channel), false))
		if err != nil {
			log.Printf("slack: reply: %v", err)
		}
		return
	}
	reply := []Section{{"Error", "The cost data could not be read. See the server log."}}
	if d, err := b.Load(ctx); err != nil {
		log.Printf("slack: load: %v", err)
	} else {
		reply = Answer(d, mention.ReplaceAllString(m.Text, ""))
	}
	thread := m.ThreadTimeStamp
	if thread == "" {
		thread = m.TimeStamp
	}
	if _, _, err := b.api.PostMessageContext(ctx, b.Channel, append(message("", reply), slack.MsgOptionTS(thread))...); err != nil {
		log.Printf("slack: reply: %v", err)
	}
}

// message shows bodies as plain text, so a tag value cannot add links or mentions.
func message(title string, sections []Section) []slack.MsgOption {
	var blocks []slack.Block
	if title != "" {
		blocks = append(blocks, slack.NewHeaderBlock(slack.NewTextBlockObject(slack.PlainTextType, title, false, false)))
	} else {
		title = sections[0].Title
	}
	for _, s := range sections {
		blocks = append(blocks, slack.NewSectionBlock(slack.NewTextBlockObject(slack.MarkdownType, "*"+s.Title+"*", false, false), nil, nil),
			slack.NewSectionBlock(slack.NewTextBlockObject(slack.PlainTextType, fit(s.Body), false, false), nil, nil))
	}
	return []slack.MsgOption{slack.MsgOptionText(title, false), slack.MsgOptionBlocks(blocks...)}
}

// fit cuts at a line break, because Slack rejects sections over 3000 characters.
func fit(s string) string {
	r := []rune(s)
	if len(r) <= 2900 {
		return s
	}
	cut := string(r[:2900])
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i]
	}
	return cut + "\n…"
}
