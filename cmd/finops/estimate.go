package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

// Only the local CLI opts into the active gcloud login. Keep the short-lived
// credential in memory and never forward project names or flags to the shell.
func localGCloud(ctx context.Context) (option.ClientOption, error) {
	c := exec.CommandContext(ctx, "gcloud", "auth", "print-access-token", "--quiet")
	data, err := c.Output()
	if err != nil || len(strings.Fields(string(data))) != 1 {
		return nil, fmt.Errorf("could not use the active gcloud session, check gcloud auth list")
	}
	token := &oauth2.Token{AccessToken: strings.TrimSpace(string(data)), TokenType: "Bearer"}
	return option.WithTokenSource(oauth2.StaticTokenSource(token)), nil
}

func estimateCmd() *cobra.Command {
	var ranges []string
	var project, worker, ownerKey, projectKey, ttlKey string
	var demo, asJSON, gcloud bool
	cmd := &cobra.Command{Use: "estimate", Short: "Estimate spend over hours, days, weeks, months or years from stored billing rates or live GCP inventory", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if project == "" && (gcloud || ownerKey != "" || projectKey != "" || ttlKey != "") {
				return fmt.Errorf("gcloud and inventory label overrides require --gcp-project")
			}
			if demo && (project != "" || worker != "") || project != "" && worker != "" {
				return fmt.Errorf("choose one source: --demo, --gcp-project or stored billing (--worker)")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			now := time.Now().UTC().Truncate(time.Second)
			periods, err := allocation.Horizons(now, ranges)
			if err != nil {
				return err
			}
			var rates []allocation.Rate
			var warnings []string
			source := "Estimated spend from recent billing"
			keys, err := core.Keys(map[string]string{"owner_key": ownerKey, "project_key": projectKey, "ttl_key": ttlKey})
			if err != nil {
				return err
			}
			switch {
			case project != "":
				source = "GCP list-price estimate for " + project
				var opts []option.ClientOption
				if gcloud {
					opt, err := localGCloud(ctx)
					if err != nil {
						return err
					}
					opts = append(opts, opt)
				}
				provider := gcp.NewProviderWithOptions(project, opts, "")
				rates, err = provider.InventoryRates(ctx, keys)
				if err != nil {
					return err
				}
			case demo:
				source = "Demo estimate from sample charges"
				rates = allocation.BillingRates(now, allocation.Demo(now))
			default:
				st, err := openStore(ctx)
				if err != nil {
					return err
				}
				defer st.Close()
				report, err := allocation.Load(ctx, st, worker, now)
				if err != nil {
					return err
				}
				for _, s := range report.Sources {
					if s.Status != "ok" {
						warnings = append(warnings, "Some sources are incomplete or stale. Check the worker sync status.")
						break
					}
				}
				rates = allocation.BillingRates(now, report)
			}
			report := allocation.Project(now, periods, rates)
			if project != "" {
				warnings = append(warnings,
					"The estimate covers running VMs and provisioned disks in us-central1 at public USD rates checked "+gcp.PriceDate+". Stopped VMs retain disk charges.",
					"It excludes negotiated pricing, discounts, taxes, licenses, networking, snapshots, GKE fees and other services.",
					"Resource labels override project labels. Inherited values are marked (project). Relative TTLs start at creation of the labeled resource or project.")
			} else {
				warnings = append(warnings, "Hourly rates use the previous seven complete UTC billing days. Groups with no charges in the last two days contribute zero. Relative TTLs start on the first recorded billing day.")
			}
			warnings = append(warnings, "These are forward estimates. Finite TTLs cap costs at expiry. Infinite, missing and invalid TTLs assume continued use for each range.")
			for _, r := range rates {
				if r.Unpriced {
					warnings = append(warnings, "Partial estimate. Unpriced resources are excluded from totals.")
					break
				}
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
					Source string   `json:"source"`
					Notes  []string `json:"notes"`
					allocation.Projection
				}{source, warnings, report})
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), estimateMarkdown(source, report, project != "", keys, warnings))
			return err
		}}
	f := cmd.Flags()
	f.StringSliceVar(&ranges, "ranges", []string{"1h", "1d", "1w", "1mo", "1y"}, "comma-separated forward ranges, e.g. 6h,2d,3w,1mo,1y (mo = calendar months)")
	f.BoolVar(&demo, "demo", false, "use offline example charges")
	f.StringVar(&worker, "worker", "", "limit stored billing to a worker")
	f.StringVar(&project, "gcp-project", "", "estimate from a live GCP inventory instead of stored billing")
	f.BoolVar(&gcloud, "gcloud", false, "use the active local gcloud session instead of application default credentials")
	f.StringVar(&ownerKey, "owner-key", "", "inventory owner label (default owner)")
	f.StringVar(&projectKey, "project-key", "", "inventory project label (default project)")
	f.StringVar(&ttlKey, "ttl-key", "", "inventory expiry label (default ttl)")
	f.BoolVar(&asJSON, "json", false, "emit the estimate for each charge group or inventory item as JSON")
	return cmd
}
