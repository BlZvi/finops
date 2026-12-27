package slackbot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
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
	Route   Routing
	Journal Journal
	AIUsers []string
	Ask     func(context.Context, string) (string, error)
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := socketmode.New(b.api)
	done := make(chan error, 1)
	go func() { done <- client.RunContext(ctx) }()
	// Keep reading and acknowledging envelopes during slow model calls.
	// Bound both the queue and concurrent work, without reordering mentions.
	mentions := make(chan slackevents.EventsAPIEvent, 16)
	actions := make(chan slack.InteractionCallback, 16)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-mentions:
				if m, ok := e.InnerEvent.Data.(*slackevents.AppMentionEvent); ok {
					b.answer(ctx, e, m)
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-actions:
				b.interact(ctx, c)
			}
		}
	}()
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
			case socketmode.EventTypeEventsAPI, socketmode.EventTypeInteractive:
				if ev.Request != nil {
					if err := client.Ack(*ev.Request); err != nil { // Slack resends what is not acknowledged within 3 seconds
						log.Printf("slack: acknowledge: %v", err)
					}
				}
				switch e := ev.Data.(type) {
				case slackevents.EventsAPIEvent:
					select {
					case mentions <- e:
					default:
						log.Print("slack: mention queue full")
					}
				case slack.InteractionCallback:
					select {
					case actions <- e:
					default:
						log.Print("slack: action queue full")
					}
				}
			}
		}
	}
}

var mention = regexp.MustCompile(`<@[^>]*>`)
var question = regexp.MustCompile(`(?i)^(?:ask\s+.+|(?:why|how|which|what|when|where|who|did|does|is|are|can|show|compare|explain)\s+.+\?)$`)

func (b *Bot) interact(ctx context.Context, c slack.InteractionCallback) {
	if b.Route.Team == "" || c.Team.ID != b.Route.Team || !strings.HasPrefix(c.Channel.ID, "D") || c.User.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, err := b.decide(ctx, c, time.Now().UTC())
	if err != nil {
		log.Print("slack: could not verify or record an owner decision")
		reply = "Unable to confirm your decision. Check with an operator."
	}
	if _, err := b.api.PostEphemeralContext(ctx, c.Channel.ID, c.User.ID, slack.MsgOptionText(reply, false)); err != nil {
		log.Print("slack: could not send action receipt")
	}
}

func (b *Bot) answer(ctx context.Context, e slackevents.EventsAPIEvent, m *slackevents.AppMentionEvent) {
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
	text := strings.TrimSpace(mention.ReplaceAllString(m.Text, ""))
	if b.Ask != nil && question.MatchString(text) {
		reply := "AI questions are unavailable for this user or channel."
		if b.Route.Team != "" && e.TeamID == b.Route.Team && !e.IsExtSharedChannel &&
			(m.UserTeam == "" || m.UserTeam == b.Route.Team) && (m.SourceTeam == "" || m.SourceTeam == b.Route.Team) &&
			slices.Contains(b.AIUsers, m.User) {
			reply = "Please use a question of at most 1,000 characters."
			if len([]rune(text)) <= 1000 {
				got, err := b.Ask(ctx, text)
				reply = "Unable to answer from the stored costs. Try the movers or report command."
				if err == nil && strings.TrimSpace(got) != "" {
					reply = got
				} else {
					log.Print("slack: AI question failed")
				}
			}
		}
		if _, err := b.api.PostEphemeralContext(ctx, b.Channel, m.User, message("", []Section{{"FinOps AI", reply}})...); err != nil {
			log.Print("slack: could not send private AI reply")
		}
		return
	}
	reply := []Section{{"Error", "The cost data could not be read. See the server log."}}
	if d, err := b.Load(ctx); err != nil {
		log.Printf("slack: load: %v", err)
	} else {
		reply = Answer(d, text)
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
