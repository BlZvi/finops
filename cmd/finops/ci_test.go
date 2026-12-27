package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/ci"
)

func TestCIPlanAndBudget(t *testing.T) {
	run := func(args ...string) (ci.Report, error) {
		t.Helper()
		cmd := ciCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		var r ci.Report
		if buf.Len() > 0 {
			if e := json.Unmarshal(buf.Bytes(), &r); e != nil {
				t.Fatal(e, buf.String())
			}
		}
		return r, err
	}
	prefix := []string{"--plan", "../../examples/ci-plan.json", "--account", "sandbox", "--range", "6h"}
	r, err := run(append(prefix, "--check")...)
	if err == nil || r.Passed || r.After.Unpriced != 3 || r.Change != nil {
		t.Fatal(r, err)
	}
	full := append(prefix, "--rates", "../../examples/ci-rates.json", "--policy", "../../examples/ci-policy.json")
	r, err = run(append(full, "--max-usd", "1.284", "--check")...)
	if err != nil || !r.Passed || r.Before.KnownRun != 0.618 || r.After.KnownRun != 1.284 || r.After.KnownPlanned != 0.876 || *r.Change != 0.666 || *r.PlannedChange != 0.258 {
		t.Fatal(r, err)
	}
	r, err = run(append(full, "--max-usd", "1")...)
	if err == nil || r.Passed || r.BudgetStatus != "exceeded" {
		t.Fatal(r, err)
	}
	r, err = run(append(prefix, "--max-usd", "10")...)
	if err == nil || r.BudgetStatus != "incomplete" {
		t.Fatal(r, err)
	}
	inv := []string{"--inventory", "../../examples/ci-run.json", "--rates", "../../examples/ci-rates.json", "--pipeline", "checkout-sqa", "--range", "6h", "--check"}
	r, err = run(append(inv, "--run-id", "42")...)
	if err != nil || !r.Passed || len(r.After.Items) != 1 || r.After.KnownRun != 1.2 || r.After.KnownPlanned != 0.6 || r.Before != nil || r.Change != nil {
		t.Fatal(r, err)
	}
	if _, err = run(append(inv, "--run-id", "43")...); err == nil {
		t.Fatal("accepted unmatched run")
	}
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{"required":["owner","unknown_label"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = run(append(prefix, "--policy", policy)...); err == nil || !strings.Contains(err.Error(), "unknown or repeated tag") {
		t.Fatal(err)
	}
}
