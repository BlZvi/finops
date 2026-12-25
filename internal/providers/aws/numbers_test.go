package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Cost Explorer end dates are exclusive: the previous month must end on the first of this month,
// and the current period must never be empty, not even on the first.
func TestCostPeriodsCoverWholeMonths(t *testing.T) {
	for _, tc := range []struct{ now, cs, ce, ps, pe string }{
		{"2026-03-15", "2026-03-01", "2026-03-16", "2026-02-01", "2026-03-01"},
		{"2026-01-01", "2026-01-01", "2026-01-02", "2025-12-01", "2026-01-01"},
	} {
		now, _ := time.Parse(time.DateOnly, tc.now)
		cs, ce, ps, pe := costPeriods(now.Add(5*time.Hour), 0)
		got := []string{cs.Format(time.DateOnly), ce.Format(time.DateOnly), ps.Format(time.DateOnly), pe.Format(time.DateOnly)}
		if want := []string{tc.cs, tc.ce, tc.ps, tc.pe}; strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: got %v want %v", tc.now, got, want)
		}
	}
}

// fakeAWS returns a provider whose every request goes to h.
func fakeAWS(t *testing.T, h func(body string) (int, string)) *Provider {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		code, out := h(r.Header.Get("X-Amz-Target") + " " + string(b))
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	return NewProviderWithConfig(aws.Config{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "a", SecretAccessKey: "b"}, nil
		})}, "test")
}

func denied(string) (int, string) {
	return 403, `{"__type":"AccessDeniedException","message":"not allowed"}`
}

func TestGetBudgetsReportsDeniedAccess(t *testing.T) {
	if _, err := fakeAWS(t, denied).GetBudgets(context.Background(), "1"); err == nil {
		t.Fatal("access denied looked like an account without budgets")
	}
}

func TestGetBudgetsReadsEveryPage(t *testing.T) {
	p := fakeAWS(t, func(body string) (int, string) {
		if strings.Contains(body, `"NextToken":"n"`) {
			return 200, `{"Budgets":[{"BudgetName":"two"}]}`
		}
		return 200, `{"Budgets":[{"BudgetName":"one"}],"NextToken":"n"}`
	})
	bs, err := p.GetBudgets(context.Background(), "1")
	if err != nil || len(bs) != 2 {
		t.Fatalf("%v %v", bs, err)
	}
}

func TestAuditReportsFailedChecks(t *testing.T) {
	r, err := fakeAWS(t, denied).RunAudit(context.Background(), "1", core.AuditOptions{Regions: []string{"us-east-1"},
		CheckStopped: true, CheckUnused: true, CheckUntagged: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{core.CheckVMs, core.CheckVolumes, core.CheckIPs, core.CheckNAT, core.CheckSnapshots, core.CheckDatabases, core.CheckECS, core.CheckTags, core.CheckBudgets} {
		if !r.Failed(check) {
			t.Errorf("check %s failed silently", check)
		}
	}
}
