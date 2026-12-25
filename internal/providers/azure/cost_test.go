package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

type fakeCred struct{}

func (fakeCred) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "t", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

type fakeTransport func(url, body string) (int, string)

func (f fakeTransport) Do(r *http.Request) (*http.Response, error) {
	var b []byte
	if r.Body != nil {
		b, _ = io.ReadAll(r.Body)
	}
	code, out := f(r.URL.String(), string(b))
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(out)), Request: r}, nil
}

func fakeAzure(f fakeTransport) *Provider {
	p := NewProviderWithCredential(fakeCred{}, "sub")
	p.clientOpts = &arm.ClientOptions{ClientOptions: policy.ClientOptions{Transport: f, Retry: policy.RetryOptions{MaxRetries: -1}}}
	return p
}

func usagePage(cost float64, next string) string {
	return fmt.Sprintf(`{"properties":{"nextLink":%q,"columns":[{"name":"Cost"},{"name":"UsageDate"},{"name":"ServiceName"},{"name":"Currency"}],
		"rows":[[%v,20260301,"SQL","EUR"]]}}`, next, cost)
}

func TestCostDataHasPreviousPeriodAndAllPages(t *testing.T) {
	month := time.Now().UTC().Format("2006-01")
	p := fakeAzure(func(url, body string) (int, string) {
		var q struct {
			TimePeriod struct{ From string }
		}
		_ = json.Unmarshal([]byte(body), &q)
		switch {
		case strings.Contains(url, "page2"):
			return 200, usagePage(50, "")
		case strings.HasPrefix(q.TimePeriod.From, month):
			return 200, usagePage(100, "https://management.azure.com/page2")
		}
		return 200, usagePage(100, "")
	})
	cd, err := p.GetCostData(context.Background(), "sub", core.CostFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if cd.CurrentPeriodCost != 150 || cd.PreviousPeriodCost != 100 || cd.PercentChange == nil || *cd.PercentChange != 50 || cd.Currency != "EUR" {
		t.Fatalf("%+v", cd)
	}
}

func TestScheduledSyncSkipsTagQueries(t *testing.T) {
	calls := 0
	p := fakeAzure(func(string, string) (int, string) { calls++; return 200, usagePage(1, "") })
	var _ core.TagGatedCollector = p
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		tags bool
		want int
	}{{false, 1}, {true, 1 + len(core.CostTagKeys)}} {
		calls = 0
		if _, err := p.CollectDailyTags(context.Background(), "sub", day, day, tc.tags); err != nil || calls != tc.want {
			t.Fatalf("tags=%v: %d queries, want %d (%v)", tc.tags, calls, tc.want, err)
		}
	}
}

func TestAuditReportsDeniedAccess(t *testing.T) {
	p := fakeAzure(func(string, string) (int, string) {
		return 403, `{"error":{"code":"AuthorizationFailed","message":"no"}}`
	})
	r, err := p.RunAudit(context.Background(), "sub", core.AuditOptions{CheckStopped: true, CheckUntagged: true})
	if err != nil || !r.Failed(core.CheckVMs) || !r.Failed(core.CheckTags) {
		t.Fatalf("%+v %v", r, err)
	}
}
