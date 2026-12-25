package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

func savingsCmd() *cobra.Command {
	c := &cobra.Command{Use: "savings", Short: "Savings backlog collected by the daily audit"}
	run := func(fn func(context.Context, *store.Store, []string) error) func(*cobra.Command, []string) error {
		return func(_ *cobra.Command, args []string) error {
			ctx, cancel := sigContext()
			defer cancel()
			st, err := openStore(ctx)
			if err != nil {
				return err
			}
			defer st.Close()
			return fn(ctx, st, args)
		}
	}
	byID := func(args []string, fn func(int64) error) error {
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid ID %q", args[0])
		}
		return fn(id)
	}
	var all bool
	list := &cobra.Command{Use: "list", Short: "List open findings", Args: cobra.NoArgs, RunE: run(func(ctx context.Context, st *store.Store, _ []string) error {
		items, err := st.ListSavings(ctx, all)
		if err != nil {
			return err
		}
		data := pterm.TableData{{"ID", "ACCOUNT", "KIND", "REGION", "RESOURCE", "OWNER", "USD/MONTH", "CONFIDENCE", "SINCE", "STATUS", "DETAIL"}}
		for _, s := range items {
			saving := "?"
			if s.MonthlySaving != nil {
				saving = fmt.Sprintf("%.2f", *s.MonthlySaving)
			}
			data = append(data, []string{fmt.Sprint(s.ID), s.Cloud + "/" + s.AccountID, s.Kind, s.Region, s.ResourceID, s.Owner, saving,
				s.Confidence, s.FirstSeen.Format("2006-01-02"), s.Status, s.Detail})
		}
		return pterm.DefaultTable.WithHasHeader().WithData(data).Render()
	})}
	list.Flags().BoolVar(&all, "all", false, "include resolved and dismissed findings")
	var reason string
	dismiss := &cobra.Command{Use: "dismiss ID", Short: "Hide a finding that is there on purpose", Args: cobra.ExactArgs(1),
		RunE: run(func(ctx context.Context, st *store.Store, args []string) error {
			return byID(args, func(id int64) error { return st.DismissSaving(ctx, id, reason) })
		})}
	dismiss.Flags().StringVar(&reason, "reason", "", "why it stays")
	_ = dismiss.MarkFlagRequired("reason")
	reopen := &cobra.Command{Use: "reopen ID", Short: "Undo dismiss", Args: cobra.ExactArgs(1),
		RunE: run(func(ctx context.Context, st *store.Store, args []string) error {
			return byID(args, func(id int64) error { return st.ReopenSaving(ctx, id) })
		})}
	c.AddCommand(list, dismiss, reopen)
	return c
}
