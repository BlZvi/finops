package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
	"github.com/BlZvi/finops-dashboard/internal/prices"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
	"github.com/BlZvi/finops-dashboard/internal/providers/azure"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func inventoryCmd() *cobra.Command {
	var projects, regions, subscriptions []string
	var account, profile, rates, path, directory, supplement string
	var interval time.Duration
	var demo, local, includeIPs, autoPrices bool
	cmd := &cobra.Command{Use: "inventory", Short: "Export named VM and disk metadata and optional USD rates to a JSON snapshot", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		live := len(projects)+len(subscriptions) > 0 || account != ""
		if demo == live {
			return fmt.Errorf("select --demo or explicit cloud targets")
		}
		if includeIPs && len(projects)+len(subscriptions) == 0 {
			return fmt.Errorf("--unused-ips requires a GCP project or Azure subscription")
		}
		if (account == "") != (len(regions) == 0) || account == "" && profile != "" || local && len(projects) == 0 {
			return fmt.Errorf("use --aws-account with --aws-region and --gcloud with --gcp-project")
		}
		var catalog []fleet.SKU
		if rates != "" {
			if err := readJSON(rates, &catalog); err != nil {
				return err
			}
		}
		if interval != 0 && (directory == "" || interval < time.Minute) {
			return fmt.Errorf("--interval requires --history-dir and at least 1m")
		}
		parent, cancelParent := sigContext()
		defer cancelParent()
		var public prices.Cache
		collect := func() error {
			now := time.Now().UTC().Truncate(time.Second)
			snap := fleet.Snapshot{AsOf: now, Source: "Cloud inventory", Resources: []fleet.Resource{}}
			if demo {
				snap = fleet.Demo(now)
			}
			ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
			defer cancel()
			var opts []option.ClientOption
			if local {
				opt, err := localGCloud(ctx)
				if err != nil {
					return err
				}
				opts = append(opts, opt)
			}
			for _, id := range projects {
				p := gcp.NewProviderWithOptions(id, opts, "")
				items, err := p.Inventory(ctx)
				if err != nil {
					return fmt.Errorf("inventory %s: %w", id, err)
				}
				snap.Resources = append(snap.Resources, items...)
				if includeIPs {
					ips, err := p.UnusedIPs(ctx)
					if err != nil {
						return fmt.Errorf("unused addresses in %s: %w", id, err)
					}
					snap.Resources = append(snap.Resources, ips...)
				}
			}
			if account != "" {
				p, err := aws.NewProvider(ctx, aws.AuthConfig{Profile: profile, Region: regions[0]})
				if err != nil {
					return err
				}
				items, err := p.Inventory(ctx, account, regions)
				if err != nil {
					return err
				}
				snap.Resources = append(snap.Resources, items...)
			}
			for _, id := range subscriptions {
				p, err := azure.NewProvider(ctx, azure.AuthConfig{SubscriptionID: id})
				if err != nil {
					return err
				}
				items, err := p.Inventory(ctx)
				if err != nil {
					return err
				}
				snap.Resources = append(snap.Resources, items...)
				if includeIPs {
					ips, err := p.UnusedIPs(ctx)
					if err != nil {
						return fmt.Errorf("unused addresses in %s: %w", id, err)
					}
					snap.Resources = append(snap.Resources, ips...)
				}
			}
			if supplement != "" {
				var extra struct {
					Resources []fleet.Resource `json:"resources"`
					Pods      []fleet.Pod      `json:"pods"`
					PodAsOf   *time.Time       `json:"podAsOf"`
				}
				if err := readJSON(supplement, &extra); err != nil {
					return err
				}
				snap.Resources = append(snap.Resources, extra.Resources...)
				snap.Pods = append(snap.Pods, extra.Pods...)
				snap.PodAsOf = extra.PodAsOf
			}
			if autoPrices {
				priceCtx, cancelPrices := context.WithTimeout(parent, 10*time.Minute)
				defer cancelPrices()
				rates, missing, err := public.Rates(priceCtx, snap, prices.Options{GoogleAPIKey: os.Getenv("GOOGLE_CLOUD_BILLING_API_KEY")})
				if err != nil {
					return err
				}
				catalog = rates
				for _, key := range missing {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "No public match for %q. Keeping any supplied or built-in rate.\n", key)
				}
			}
			if err := snap.Prepare(catalog); err != nil {
				return err
			}
			if directory != "" {
				name, err := insights.WriteSnapshot(directory, snap)
				if err == nil {
					log.Printf("Saved %d resources to %s", len(snap.Resources), name)
				}
				return err
			}
			if path == "" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(snap)
			}
			data, err := json.MarshalIndent(snap, "", "  ")
			if err != nil {
				return err
			}
			if strings.TrimSpace(path) == "" {
				return fmt.Errorf("choose a file path")
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			if _, err = f.Write(data); err != nil {
				_ = f.Close()
				return err
			}
			return f.Close()
		}
		if interval == 0 {
			return collect()
		}
		for {
			if err := collect(); err != nil {
				log.Printf("Inventory refresh failed. Previous history retained. %v", err)
			}
			select {
			case <-parent.Done():
				return nil
			case <-time.After(interval):
			}
		}
	}}
	f := cmd.Flags()
	f.StringSliceVar(&projects, "gcp-project", nil, "GCP project IDs")
	f.BoolVar(&local, "gcloud", false, "use active gcloud login")
	f.BoolVar(&includeIPs, "unused-ips", false, "include unused static external IPv4 addresses in Azure and GCP")
	f.StringVar(&account, "aws-account", "", "expected AWS account ID (checked against STS)")
	f.StringSliceVar(&regions, "aws-region", nil, "AWS regions")
	f.StringVar(&profile, "aws-profile", "", "optional AWS SDK profile")
	f.StringSliceVar(&subscriptions, "azure-subscription", nil, "Azure subscription IDs")
	f.StringVar(&rates, "rates", "", "JSON array of USD rates for exact location, kind and class")
	f.BoolVar(&autoPrices, "catalog-prices", false, "look up public USD prices on collection, refreshing daily or for new classes")
	f.StringVar(&path, "out", "", "new output file, defaults to stdout")
	f.StringVar(&directory, "history-dir", "", "append a timestamped snapshot in a dedicated directory")
	f.DurationVar(&interval, "interval", 0, "repeat collection after each interval, for example 6h")
	f.StringVar(&supplement, "supplement", "", "extra inventory JSON with databases, IPs, pods or other resources")
	f.BoolVar(&demo, "demo", false, "offline multi-cloud example")
	cmd.MarkFlagsMutuallyExclusive("out", "history-dir")
	cmd.MarkFlagsMutuallyExclusive("demo", "supplement")
	cmd.MarkFlagsMutuallyExclusive("demo", "catalog-prices")
	cmd.MarkFlagsMutuallyExclusive("rates", "catalog-prices")
	return cmd
}
