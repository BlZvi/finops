package slackbot

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/slack-go/slack"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Journal is deliberately limited to notifications and their audit trail.
// There is no cloud client or executor behind an interactive Slack action.
type Journal interface {
	ClaimSlackNotice(context.Context, store.SlackNotice) (int, error)
	MarkSlackSent(context.Context, string, int, string, string) error
	SlackNotice(context.Context, string) (store.SlackNotice, error)
	DecideSlackNotice(context.Context, store.SlackNotice) (bool, error)
}

type Reminder struct {
	store.SlackNotice
	Body string `json:"body"`
}

func reminder(s store.SlackSubject, deadline time.Time, body string) Reminder {
	// Hash the stable identity only. A different spend estimate on tomorrow's
	// sync must not cause a second notification for the same expiry.
	key, _ := json.Marshal(s)
	return Reminder{store.SlackNotice{ID: fmt.Sprintf("%x", sha256.Sum256(key)), Subject: s, Deadline: deadline.UTC()}, body}
}

type Routing struct {
	Team   string
	Owners map[string]string
	Lead   time.Duration
}

func (r Routing) subject(owner, cloud, account string) store.SlackSubject {
	return store.SlackSubject{Owner: owner, Cloud: cloud, Account: account, Team: r.Team, Recipient: r.Owners[owner]}
}

func (r Routing) Reminders(d Data) []Reminder {
	var out []Reminder
	rates := allocation.BillingRates(d.Now, d.Costs)
	for i, line := range d.Costs.Lines {
		s := r.subject(line.Owner, line.Cloud, line.Account)
		end, err := time.Parse(time.RFC3339Nano, line.Expiry)
		if err != nil || s.Recipient == "" || rates[i].State == "Inactive" {
			continue
		}
		s.Project, s.Currency, s.Expiry, s.TTL = line.Project, line.Currency, line.Expiry, line.TTL
		switch {
		case end.After(d.Now) && end.Sub(d.Now) <= r.Lead && rates[i].Hourly > 0:
			s.Kind = "expiring"
			out = append(out, reminder(s, end, fmt.Sprintf("Expires %s. Recent average %.2f %s/day.", s.Expiry, line.Daily, clean(s.Currency))))
		case !end.After(d.Now) && line.AfterExpiry > 0:
			s.Kind = "billed_after_expiry"
			out = append(out, reminder(s, d.Now.Add(72*time.Hour), fmt.Sprintf("Expired %s. Recorded %.2f %s after expiry in the last seven complete UTC days.", s.Expiry, line.AfterExpiry, clean(s.Currency))))
		}
	}
	for _, f := range d.Savings {
		s := r.subject(f.Owner, f.Cloud, f.AccountID)
		if s.Recipient == "" || f.Status != "open" || f.LastSeen.Before(d.Now.Add(-36*time.Hour)) {
			continue
		}
		s.Resource, s.Kind, s.Finding = f.ResourceID, "waste", fmt.Sprintf("#%d %s", f.ID, f.Kind)
		out = append(out, reminder(s, d.Now.Add(7*24*time.Hour), clean(s.Finding)+" · "+clean(f.Detail)))
	}
	return out
}

func directOwner(row fleet.Row) bool {
	return strings.HasPrefix(row.Sources["owner"], "resource:") && !slices.Contains(row.Conflicts, "owner")
}

func (r Routing) resource(row fleet.Row) store.SlackSubject {
	s := r.subject(row.Tags["owner"], row.Cloud, row.Account)
	s.Resource, s.Project, s.Expiry, s.TTL = row.ID, row.Tags["project"], row.Expires, row.Tags["ttl"]
	return s
}

// InventoryReminders never infers a post-expiry bill from inventory or list prices.
func (r Routing) InventoryReminders(now time.Time, snap fleet.Snapshot, p insights.Policy) ([]Reminder, error) {
	if snap.Demo || snap.AsOf.After(now) || now.Sub(snap.AsOf) > 36*time.Hour {
		return nil, errors.New("owner notices require a non-demo inventory from the last 36 hours")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	_, rows, err := snap.Analyze("1mo", 0, nil)
	if err != nil {
		return nil, err
	}
	var out []Reminder
	for _, row := range rows {
		s := r.resource(row)
		if s.Recipient == "" || !directOwner(row) {
			continue
		}
		if issues := insights.Check(snap.AsOf, row, p); len(issues) > 0 {
			s.Kind, s.Finding = "tags", strings.Join(issues, ", ")
			out = append(out, reminder(s, now.Add(24*time.Hour), s.Finding))
			s.Finding = ""
		}
		if end, err := time.Parse(time.RFC3339Nano, row.Expires); err == nil && end.After(now) && end.Sub(now) <= r.Lead && len(row.Conflicts) == 0 {
			s.Kind = "expiring"
			out = append(out, reminder(s, end, "Resource expires "+s.Expiry))
		}
		if row.Finding != "" {
			s.Kind, s.Finding = "waste", row.Finding
			out = append(out, reminder(s, now.Add(72*time.Hour), row.Finding+" in the inventory snapshot. Check current state and dependencies."))
		}
	}
	return out, nil
}

func (r Routing) StopRequest(now time.Time, snap fleet.Snapshot, id string) (Reminder, error) {
	deadline := snap.AsOf.Add(15 * time.Minute)
	if snap.Demo || snap.AsOf.After(now) || !now.Before(deadline) || id == "" {
		return Reminder{}, errors.New("stop review needs an exact ID and a non-demo inventory less than 15 minutes old")
	}
	_, rows, err := snap.Analyze("1mo", 0, map[string]string{"id": id})
	if err != nil || len(rows) != 1 {
		return Reminder{}, errors.New("expected one exact resource ID")
	}
	row := rows[0]
	s := r.resource(row)
	plan, err := fleet.Preview(snap.AsOf, row, "stop", "")
	if err != nil || !directOwner(row) || s.Recipient == "" || len(plan.Blocked) != 0 {
		return Reminder{}, fmt.Errorf("stop review needs a mapped direct owner and eligible VM: %s", strings.Join(plan.Blocked, ", "))
	}
	if len(id) > 1024 || strings.ContainsAny(id, "\r\n") {
		return Reminder{}, errors.New("resource ID cannot be safely displayed")
	}
	s.Kind, s.Snapshot = "stop", snap.AsOf.UTC().Format(time.RFC3339Nano)
	return reminder(s, deadline, fmt.Sprintf("Expired %s. Proposed operation for separate operator review: %s. Approval records consent only. Nothing will be stopped by Slack.", s.Expiry, plan.Operation)), nil
}

func actionFor(kind string) (string, string) {
	switch kind {
	case "expiring", "billed_after_expiry":
		return "extend_24h", "Request 24h extension"
	case "waste":
		return "acknowledge", "Acknowledge finding"
	case "stop":
		return "approve_stop", "Approve stop request"
	}
	return "", ""
}

func (n Reminder) Text() string {
	s := n.Subject
	t := fmt.Sprintf("%s / %s · %s · Owner %s", clean(s.Cloud), clean(s.Account), cmp.Or(clean(s.Project), "no project"), clean(s.Owner))
	if s.Resource != "" {
		t += "\nResource " + strings.Join(strings.Fields(s.Resource), " ")
	}
	t += "\n" + n.Body
	if _, label := actionFor(s.Kind); label != "" {
		t += "\n" + label + " by " + n.Deadline.Format(time.RFC3339) + ". No cloud changes."
	}
	return t
}

func (n Reminder) options() []slack.MsgOption {
	opts := message("", []Section{{"FinOps owner review", n.Text()}})
	id, label := actionFor(n.Subject.Kind)
	if id == "" {
		return opts
	}
	plain := func(s string) *slack.TextBlockObject {
		return slack.NewTextBlockObject(slack.PlainTextType, s, false, false)
	}
	button := slack.NewButtonBlockElement(id, n.ID, plain(label))
	if id == "approve_stop" {
		button.WithConfirm(slack.NewConfirmationBlockObject(plain("Approve stop request?"), plain("Record approval for separate operator review. This does not stop the VM."), plain("Record approval"), plain("Cancel")))
	}
	return append(opts, slack.MsgOptionBlocks(slack.NewActionBlock("", button)))
}

func (b *Bot) SendReminders(ctx context.Context, notices []Reminder) (int, error) {
	if len(notices) == 0 {
		return 0, nil
	}
	if b.Journal == nil || b.Route.Team == "" {
		return 0, errors.New("configure Slack owner routing first")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	auth, err := b.api.AuthTestContext(check)
	cancel()
	if err != nil || auth == nil || auth.TeamID != b.Route.Team {
		return 0, errors.New("could not verify Slack workspace against team_id")
	}
	var failures []error
	var nextPost time.Time
	conversations := make(map[string]string)
	sent := 0
	for _, n := range notices {
		if err := ctx.Err(); err != nil {
			return sent, errors.Join(err, errors.Join(failures...))
		}
		s := n.Subject
		if s.Team != b.Route.Team || s.Recipient == "" || s.Recipient != b.Route.Owners[s.Owner] {
			return sent, errors.New("invalid Slack owner routing")
		}
		attempt, err := b.Journal.ClaimSlackNotice(ctx, n.SlackNotice)
		if err != nil {
			return sent, err
		}
		if attempt == 0 {
			continue
		}
		// Pace actual delivery, never the (usually much larger) set of
		// previously sent reminders. Leave rejected calls for the next sweep.
		if wait := time.Until(nextPost); wait > 0 {
			select {
			case <-ctx.Done():
				return sent, errors.Join(ctx.Err(), errors.Join(failures...))
			case <-time.After(wait):
			}
		}
		err = b.sendDM(ctx, n, attempt, conversations)
		nextPost = time.Now().Add(time.Second)
		if err != nil {
			failures = append(failures, fmt.Errorf("owner notice %s: %w", n.ID, err))
			var limited *slack.RateLimitedError
			if errors.As(err, &limited) {
				break
			}
			continue
		}
		sent++
	}
	return sent, errors.Join(failures...)
}

func (b *Bot) sendDM(ctx context.Context, n Reminder, attempt int, conversations map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	user := n.Subject.Recipient
	if conversations[user] == "" {
		dm, _, _, err := b.api.OpenConversationContext(ctx, &slack.OpenConversationParameters{Users: []string{user}})
		if err != nil {
			return err
		}
		if dm == nil || !strings.HasPrefix(dm.ID, "D") {
			return errors.New("expected a private conversation")
		}
		conversations[user] = dm.ID
	}
	channel, ts, err := b.api.PostMessageContext(ctx, conversations[user], n.options()...)
	if err != nil {
		return err
	}
	if channel != conversations[user] || ts == "" {
		return errors.New("unconfirmed Slack delivery")
	}
	return b.Journal.MarkSlackSent(ctx, n.ID, attempt, channel, ts)
}

func (b *Bot) decide(ctx context.Context, c slack.InteractionCallback, now time.Time) (string, error) {
	const declined = "This action is unavailable, expired or already recorded."
	if b.Journal == nil || c.Type != slack.InteractionTypeBlockActions || len(c.ActionCallback.BlockActions) != 1 ||
		b.Route.Team == "" || c.Team.ID != b.Route.Team || c.User.ID == "" || c.Container.Type != "message" ||
		c.Channel.ID != c.Container.ChannelID || !strings.HasPrefix(c.Channel.ID, "D") || c.Container.MessageTs == "" {
		return declined, nil
	}
	a := c.ActionCallback.BlockActions[0]
	if a == nil || a.Type != "button" || len(a.Value) != 64 {
		return declined, nil
	}
	n, err := b.Journal.SlackNotice(ctx, a.Value)
	if err != nil {
		return declined, err
	}
	s := n.Subject
	action, _ := actionFor(s.Kind)
	if action == "" || action != a.ActionID || c.User.ID != s.Recipient || b.Route.Owners[s.Owner] != c.User.ID ||
		s.Team != c.Team.ID || n.Channel != c.Channel.ID || n.MessageTS != c.Container.MessageTs ||
		n.Decision != "" || n.SentAt == nil || !now.Before(n.Deadline) {
		return declined, nil
	}
	n.Actor, n.Decision = c.User.ID, action
	reply := "Finding acknowledged. It remains visible for review."
	switch action {
	case "extend_24h":
		end, err := time.Parse(time.RFC3339Nano, s.Expiry)
		if err != nil {
			return declined, err
		}
		if now.After(end) {
			end = now
		}
		proposed := end.UTC().Add(24 * time.Hour)
		n.ProposedExpiry = &proposed
		reply = "Extension requested until " + proposed.Format(time.RFC3339) + ". Cloud tags are unchanged."
	case "approve_stop":
		reply = "Stop request approved for separate operator review. No VM was stopped."
	}
	if ok, err := b.Journal.DecideSlackNotice(ctx, n); err != nil || !ok {
		return declined, err
	}
	return reply, nil
}
