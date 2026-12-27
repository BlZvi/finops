package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/commitments"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
)

func commitmentsCmd() *cobra.Command {
	var account, profile, service, details, catalog, sub, through, out string
	var days int
	var demo, billed bool
	cmd := &cobra.Command{Use: "commitments", Short: "Export Savings Plans and reservation coverage from Azure CSV or opt-in AWS Cost Explorer", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		now := time.Now().UTC()
		today := now.Truncate(24 * time.Hour)
		azure := details != "" || catalog != "" || sub != ""
		if demo {
			if azure || account != "" || profile != "" || billed || through != "" || cmd.Flags().Changed("days") || cmd.Flags().Changed("aws-reservation-service") {
				return fmt.Errorf("use --demo with only --out")
			}
		} else if account == "" && !azure {
			return fmt.Errorf("choose --demo, Azure CSV input or an explicit AWS account")
		}
		if azure && (details == "" || catalog == "" || strings.TrimSpace(sub) == "") {
			return fmt.Errorf("for Azure, specify --azure-cost-details, --azure-eligibility and --azure-subscription")
		}
		if account == "" && (profile != "" || billed || cmd.Flags().Changed("aws-reservation-service")) {
			return fmt.Errorf("AWS options require --aws-account")
		}
		if account != "" && !billed {
			return fmt.Errorf("AWS Cost Explorer requests incur charges, explicitly enable --allow-billed to proceed")
		}
		if out != "" {
			if _, err := os.Lstat(out); !os.IsNotExist(err) || strings.TrimSpace(out) == "" {
				return fmt.Errorf("choose a new output file")
			}
		}
		until := today
		if account != "" {
			// Savings Plans coverage requires an exclusive end before today.
			until = until.AddDate(0, 0, -1)
		}
		if through != "" {
			date, err := time.Parse(time.DateOnly, through)
			if err != nil || !date.Before(until) {
				return fmt.Errorf("--through must be a UTC date before %s", until.Format(time.DateOnly))
			}
			until = date.AddDate(0, 0, 1)
		}
		if days < 1 || days > 365 {
			return fmt.Errorf("--days must be between 1 and 365")
		}
		from := until.AddDate(0, 0, -days)
		if account != "" && from.Before(time.Date(today.Year()-1, today.Month(), 1, 0, 0, 0, 0, time.UTC)) {
			return fmt.Errorf("AWS coverage starts no earlier than the first day of this month last year")
		}
		r := commitments.Report{From: from.Format(time.DateOnly), Through: until.AddDate(0, 0, -1).Format(time.DateOnly), Lines: []commitments.Line{}}
		if demo {
			r = commitments.Demo(now)
		}
		if azure {
			file, err := os.Open(details)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			meters, err := os.Open(catalog)
			if err != nil {
				return err
			}
			defer func() { _ = meters.Close() }()
			lines, err := commitments.AzureCoverage(file, meters, sub, from, until)
			if err != nil {
				return err
			}
			r.Lines = append(r.Lines, lines...)
		}
		if account != "" {
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
			defer cancel()
			provider, err := aws.NewProvider(ctx, aws.AuthConfig{Profile: profile, Region: "us-east-1"})
			if err != nil {
				return err
			}
			lines, err := provider.CommitmentCoverage(ctx, account, from, until, service)
			if err != nil {
				return err
			}
			r.Lines = append(r.Lines, lines...)
		}
		if err := r.Validate(now); err != nil {
			return err
		}
		if out == "" {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		}
		file, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(file).Encode(r); err != nil {
			_ = file.Close()
			return err
		}
		return file.Close()
	}}
	f := cmd.Flags()
	f.BoolVar(&demo, "demo", false, "offline example coverage")
	f.BoolVar(&billed, "allow-billed", false, "allow billed read-only AWS Cost Explorer requests")
	f.StringVar(&account, "aws-account", "", "expected AWS account ID, verified with STS")
	f.StringVar(&profile, "aws-profile", "", "optional AWS SDK profile")
	f.StringVar(&service, "aws-reservation-service", "Amazon Elastic Compute Cloud - Compute", "one supported Cost Explorer reservation service")
	f.StringVar(&details, "azure-cost-details", "", "local MCA cost details CSV with PAYG amounts")
	f.StringVar(&catalog, "azure-eligibility", "", "local Microsoft CommitmentDiscountEligibility.csv")
	f.StringVar(&sub, "azure-subscription", "", "subscription ID to select in the Azure export")
	f.StringVar(&out, "out", "", "new JSON snapshot path, default stdout")
	f.IntVar(&days, "days", 30, "completed UTC days, 1 to 365")
	f.StringVar(&through, "through", "", "inclusive YYYY-MM-DD, default yesterday or two days ago for AWS")
	return cmd
}
