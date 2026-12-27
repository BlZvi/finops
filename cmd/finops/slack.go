package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/config"
	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/notify"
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
	return slackbot.New(token, app, cfg.SlackBot.Channel, func(ctx context.Context) (slackbot.Data, error) {
		return slackbot.Load(ctx, st, time.Now())
	})
}

func slackCmd() *cobra.Command {
	c := &cobra.Command{Use: "slack", Short: "Daily Slack report (`finops serve` sends it and answers in Slack)"}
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
	c.AddCommand(report)
	return c
}
