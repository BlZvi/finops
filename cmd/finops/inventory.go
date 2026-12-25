package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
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
	var account, profile, rates, path string
	var demo, local bool
	cmd := &cobra.Command{Use: "inventory", Short: "Export named VM and disk metadata and optional USD rates to a JSON snapshot", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		live := len(projects)+len(subscriptions) > 0 || account != ""
		if demo == live {
			return fmt.Errorf("select --demo or explicit cloud targets")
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
		now := time.Now().UTC().Truncate(time.Second)
		snap := fleet.Snapshot{AsOf: now, Source: "Cloud inventory", Resources: []fleet.Resource{}}
		if demo {
			snap = fleet.Demo(now)
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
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
			items, err := gcp.NewProviderWithOptions(id, opts, "").Inventory(ctx)
			if err != nil {
				return fmt.Errorf("inventory %s: %w", id, err)
			}
			snap.Resources = append(snap.Resources, items...)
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
		}
		if err := snap.Prepare(catalog); err != nil {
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
	}}
	f := cmd.Flags()
	f.StringSliceVar(&projects, "gcp-project", nil, "GCP project IDs")
	f.BoolVar(&local, "gcloud", false, "use active gcloud login")
	f.StringVar(&account, "aws-account", "", "expected AWS account ID (checked against STS)")
	f.StringSliceVar(&regions, "aws-region", nil, "AWS regions")
	f.StringVar(&profile, "aws-profile", "", "optional AWS SDK profile")
	f.StringSliceVar(&subscriptions, "azure-subscription", nil, "Azure subscription IDs")
	f.StringVar(&rates, "rates", "", "JSON array of USD rates for exact location, kind and class")
	f.StringVar(&path, "out", "", "new output file, defaults to stdout")
	f.BoolVar(&demo, "demo", false, "offline multi-cloud example")
	return cmd
}
