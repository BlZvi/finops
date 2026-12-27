package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/commitments"
)

func TestCommitmentsAzureCSV(t *testing.T) {
	dir := t.TempDir()
	details := filepath.Join(dir, "details.csv")
	catalog := filepath.Join(dir, "meters.csv")
	if err := os.WriteFile(details, []byte(`SubscriptionId,Date,ChargeType,MeterId,PricingModel,MeterCategory,BillingCurrency,paygCostInBillingCurrency
sub,2026-02-01,Usage,m1,SavingsPlan,Compute,GBP,1
sub,2026-02-01,Usage,m1,OnDemand,Compute,GBP,3
sub,2026-02-02,Usage,m1,OnDemand,Compute,GBP,300
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog, []byte(`MeterId,x_CommitmentDiscountSpendEligibility,x_CommitmentDiscountUsageEligibility
m1,Eligible,Not Eligible
`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := commitmentsCmd()
	cmd.SetArgs([]string{"--azure-cost-details", details, "--azure-eligibility", catalog, "--azure-subscription", "sub", "--through", "2026-02-01", "--days", "1"})
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var r commitments.Report
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil || r.From != "2026-02-01" || r.Through != r.From || len(r.Lines) != 1 || r.Lines[0].Currency != "GBP" || r.Lines[0].Coverage == nil || *r.Lines[0].Coverage != 25 {
		t.Fatal(r, err)
	}
}

func TestCommitmentsCLI(t *testing.T) {
	run := func(args ...string) error {
		cmd := commitmentsCmd()
		cmd.SetArgs(args)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		return cmd.Execute()
	}
	if err := run("--aws-account", "123"); err == nil || !strings.Contains(err.Error(), "allow-billed") {
		t.Fatal("implicit billing permitted", err)
	}
	if err := run("--azure-cost-details", "missing"); err == nil || !strings.Contains(err.Error(), "--azure-eligibility") {
		t.Fatal("incomplete Azure flags permitted", err)
	}
	path := filepath.Join(t.TempDir(), "coverage.json")
	if err := run("--demo", "--out", path); err != nil {
		t.Fatal(err)
	}
	var r commitments.Report
	if err := strictJSON(path, &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(time.Now()); err != nil || !r.Demo || len(r.Lines) == 0 {
		t.Fatal(r, err)
	}
	if run("--demo", "--out", path) == nil {
		t.Fatal("allowed overwriting snapshot")
	}
}
