package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/prices"
)

func pricesCmd() *cobra.Command {
	var inventory, out string
	var discount float64
	var partial bool
	cmd := &cobra.Command{Use: "prices", Short: "Fetch public USD list prices for an inventory and generate an exact --rates file", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var snapshot fleet.Snapshot
		if err := readJSON(inventory, &snapshot); err != nil {
			return err
		}
		if out != "" {
			if _, err := os.Lstat(out); err == nil || !os.IsNotExist(err) {
				return fmt.Errorf("choose a new output path")
			}
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
		defer cancel()
		rates, missing, err := prices.Generate(ctx, snapshot, prices.Options{DiscountPct: discount, GoogleAPIKey: os.Getenv("GOOGLE_CLOUD_BILLING_API_KEY")})
		if err != nil {
			return err
		}
		for _, key := range missing {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Unpriced: %q\n", key)
		}
		if len(missing) > 0 && !partial {
			return fmt.Errorf("%d classes unpriced, use --allow-partial to export matches only", len(missing))
		}
		if len(rates) == 0 {
			return fmt.Errorf("no billable classes matched a public price")
		}
		if out == "" {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(rates)
		}
		f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rates); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}}
	f := cmd.Flags()
	f.StringVar(&inventory, "inventory", "", "inventory snapshot JSON to price")
	_ = cmd.MarkFlagRequired("inventory")
	f.StringVar(&out, "out", "", "new rates JSON file, defaults to stdout")
	f.Float64Var(&discount, "discount-pct", 0, "approved uniform discount percentage applied by inventory")
	f.BoolVar(&partial, "allow-partial", false, "emit only matched classes and report gaps on stderr")
	return cmd
}
