package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/config"
	"github.com/BlZvi/finops-dashboard/internal/ai"
	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/pilot"
	"github.com/BlZvi/finops-dashboard/internal/slackbot"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func newSlackBot(cfg *config.Config, st *store.Store) (*slackbot.Bot, error) {
	token, err := notify.ResolveSecret(cfg.SlackBot.BotToken)
	if err != nil {
		return nil, fmt.Errorf("slack_bot.bot_token: %w", err)
	}
	var app string
	if cfg.SlackBot.AppToken != "" {
		if app, err = notify.ResolveSecret(cfg.SlackBot.AppToken); err != nil {
			return nil, fmt.Errorf("slack_bot.app_token: %w", err)
		}
	}
	bot, err := slackbot.New(token, app, cfg.SlackBot.Channel, func(ctx context.Context) (slackbot.Data, error) {
		return slackbot.Load(ctx, st, time.Now())
	})
	if err != nil {
		return nil, err
	}
	bot.Route = routing(cfg.SlackBot)
	bot.Journal = st
	if cfg.SlackBot.AIQuestions && cfg.SlackBot.AllowAIDataSharing {
		bot.AIUsers = cfg.SlackBot.AIUsers
		bot.Ask = func(ctx context.Context, text string) (string, error) {
			ro, err := store.OpenEnv(ctx, store.AIDatabaseURLEnv)
			if err != nil {
				return "", err
			}
			defer ro.Close()
			var safe bool
			if err := ro.Pool.QueryRow(ctx, `SELECT current_user='finops_ai' AND current_setting('transaction_read_only')='on'`).Scan(&safe); err != nil || !safe {
				return "", errors.New("answering Slack questions requires a read-only finops_ai login")
			}
			m, err := newAIModel(ctx, cfg.AI, cfg.AI.Model)
			if err != nil {
				return "", err
			}
			return slackbot.AskCosts(ctx, m, &ai.DBTools{Pool: ro.Pool}, time.Now(), text)
		}
	}
	return bot, nil
}

func routing(c config.SlackBotConfig) slackbot.Routing {
	lead, _ := time.ParseDuration(c.ReminderLead) // validated by loadPlatformConfig
	return slackbot.Routing{Team: c.TeamID, Owners: c.Owners, Lead: lead}
}

func slackCmd() *cobra.Command {
	c := &cobra.Command{Use: "slack", Short: "Preview Slack reports, request owner reviews and inspect decisions"}
	var send, demo bool
	report := &cobra.Command{Use: "report", Short: "Print the daily report, or send it now with --send", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if demo {
			now := time.Now().UTC()
			_, err := fmt.Fprintln(cmd.OutOrStdout(), slackbot.Text(slackbot.Report(slackbot.Data{Now: now, Costs: allocation.Demo(now)})))
			return err
		}
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		if send {
			if cfg.SlackBot.Channel == "" {
				return errors.New("--send needs [slack_bot] in the config file (--config-file)")
			}
			bot, err := newSlackBot(cfg, st)
			if err != nil {
				return err
			}
			return bot.Send(ctx)
		}
		d, err := slackbot.Load(ctx, st, time.Now())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), slackbot.Text(slackbot.Report(d)))
		return err
	}}
	report.Flags().BoolVar(&send, "send", false, "send to the configured channel")
	report.Flags().BoolVar(&demo, "demo", false, "show the TTL forecast with example charges, no database required")
	report.MarkFlagsMutuallyExclusive("send", "demo")
	c.AddCommand(report, remindersCmd(), requestStopCmd(), slackActionsCmd())
	return c
}

// A reminder sweep can follow an inventory collector. Stop reviews still
// require an explicit file because the owner consents to a specific snapshot.
func reminderInventory(path string) (*fleet.Snapshot, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		paths, err := insights.ArchiveFiles(path)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, errors.New("no completed inventory snapshots for owner reminders")
		}
		path = paths[len(paths)-1]
	}
	return loadSnapshot(path)
}

// Independent sources can still deliver scheduled reminders if one is down.
// An explicit --send fails before posting anything if the preview is incomplete.
func ownerReminders(ctx context.Context, st *store.Store, r slackbot.Routing, inventory, policy string, plan *pilot.Plan) ([]slackbot.Reminder, error) {
	now := time.Now().UTC()
	d := slackbot.Data{Now: now}
	var costErr, savingsErr error
	worker := ""
	if plan != nil {
		worker = plan.Worker
	}
	d.Costs, costErr = allocation.Load(ctx, st, worker, now)
	d.Savings, savingsErr = st.ListSavings(ctx, false)
	if plan != nil {
		allowed := map[[2]string]bool{}
		for _, t := range plan.Targets {
			allowed[[2]string{t.Cloud, t.Account}] = true
		}
		filtered := d.Savings[:0]
		for _, f := range d.Savings {
			if allowed[[2]string{f.Cloud, f.AccountID}] {
				filtered = append(filtered, f)
			}
		}
		d.Savings = filtered
	}
	out := r.Reminders(d)
	err := errors.Join(costErr, savingsErr)
	if inventory == "managed" {
		if !plan.HasInventory() {
			return out, errors.Join(err, errors.New("no managed inventory configured"))
		}
		history := plan.History()
		if len(history) == 0 {
			return out, errors.Join(err, errors.New("managed inventory pending"))
		}
		extra, invErr := inventoryReminders(now, r, &history[len(history)-1], policy)
		return append(out, extra...), errors.Join(err, invErr)
	}
	if inventory == "" {
		if policy != "" {
			return out, errors.Join(err, errors.New("--policy requires --inventory"))
		}
		return out, err
	}
	snapshot, loadErr := reminderInventory(inventory)
	if loadErr != nil {
		return out, errors.Join(err, loadErr)
	}
	extra, invErr := inventoryReminders(now, r, snapshot, policy)
	return append(out, extra...), errors.Join(err, invErr)
}

func inventoryReminders(now time.Time, r slackbot.Routing, snapshot *fleet.Snapshot, policy string) ([]slackbot.Reminder, error) {
	var p insights.Policy
	if policy != "" {
		if err := strictJSON(policy, &p); err != nil {
			return nil, err
		}
	}
	return r.InventoryReminders(now, *snapshot, p)
}

func deliverNotices(cmd *cobra.Command, cfg *config.Config, st *store.Store, notices []slackbot.Reminder, send bool) error {
	if !send {
		if notices == nil {
			notices = []slackbot.Reminder{}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(notices)
	}
	bot, err := newSlackBot(cfg, st)
	if err != nil {
		return err
	}
	sent, err := bot.SendReminders(cmd.Context(), notices)
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Sent %d owner messages from %d candidates.\n", sent, len(notices))
	return err
}

func remindersCmd() *cobra.Command {
	var demo, send bool
	var inventory, policy, worker string
	cmd := &cobra.Command{Use: "reminders", Short: "Preview owner notices, or send eligible DMs with --send", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if demo {
			now := time.Now().UTC()
			r := slackbot.Routing{Team: "TEXAMPLE", Owners: map[string]string{"Maya Patel": "UEXAMPLE"}, Lead: 72 * time.Hour}
			return deliverNotices(cmd, nil, nil, r.Reminders(slackbot.Data{Now: now, Costs: allocation.Demo(now)}), false)
		}
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		if len(cfg.SlackBot.Owners) == 0 {
			return errors.New("configure slack_bot.owners first")
		}
		if inventory == "" {
			inventory = cfg.SlackBot.Inventory
		}
		if policy == "" {
			policy = cfg.SlackBot.Policy
		}
		st, err := openStore(cmd.Context())
		if err != nil {
			return err
		}
		defer st.Close()
		var plan *pilot.Plan
		if inventory == "managed" {
			plan, err = managedPlan(cfg, worker)
			if err != nil {
				return err
			}
			if !plan.HasInventory() {
				return errors.New("no managed inventory configured")
			}
			if err = plan.Restore(cmd.Context(), st); err != nil {
				return err
			}
		}
		notices, err := ownerReminders(cmd.Context(), st, routing(cfg.SlackBot), inventory, policy, plan)
		if err != nil {
			return err
		}
		return deliverNotices(cmd, cfg, st, notices, send)
	}}
	cmd.Flags().BoolVar(&demo, "demo", false, "offline example, no database or tokens")
	cmd.Flags().BoolVar(&send, "send", false, "send mapped owner notices via Slack")
	cmd.Flags().StringVar(&worker, "worker", "billing", "worker for --inventory managed")
	cmd.Flags().StringVar(&inventory, "inventory", "", "also review a snapshot, a history directory or managed inventory (managed)")
	cmd.Flags().StringVar(&policy, "policy", "", "JSON tag policy for inventory notices")
	for _, f := range []string{"send", "inventory", "policy"} {
		cmd.MarkFlagsMutuallyExclusive("demo", f)
	}
	return cmd
}

func requestStopCmd() *cobra.Command {
	var inventory, id string
	var send bool
	cmd := &cobra.Command{Use: "request-stop", Short: "Preview a VM stop approval request. Slack cannot stop the VM.", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		if inventory == "" || id == "" {
			return errors.New("--inventory and --id are required")
		}
		snapshot, err := loadSnapshot(inventory)
		if err != nil {
			return err
		}
		notice, err := routing(cfg.SlackBot).StopRequest(time.Now().UTC(), *snapshot, id)
		if err != nil {
			return err
		}
		var st *store.Store
		if send {
			st, err = openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer st.Close()
		}
		return deliverNotices(cmd, cfg, st, []slackbot.Reminder{notice}, send)
	}}
	cmd.Flags().StringVar(&inventory, "inventory", "", "fresh non-demo snapshot")
	cmd.Flags().StringVar(&id, "id", "", "one exact VM ID")
	cmd.Flags().BoolVar(&send, "send", false, "send the approval request to its mapped owner")
	return cmd
}

func slackActionsCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{Use: "actions", Short: "List owner notices and recorded decisions as JSON", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if limit < 1 || limit > 1000 {
			return errors.New("choose --limit from 1 to 1000")
		}
		st, err := openStore(cmd.Context())
		if err != nil {
			return err
		}
		defer st.Close()
		rows, err := st.SlackNotices(cmd.Context(), limit)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(rows)
	}}
	cmd.Flags().IntVar(&limit, "limit", 100, "most recent records")
	return cmd
}
