package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestCommitmentScopedCoverageAndPagination(t *testing.T) {
	const service = "Amazon Relational Database Service"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		if target == "" {
			w.Header().Set("Content-Type", "text/xml")
			_, _ = fmt.Fprint(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>123</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
			return
		}
		var in struct {
			Filter                                types.Expression
			TimePeriod                            struct{ Start, End string }
			NextToken, NextPageToken, Granularity string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.TimePeriod.Start != "2026-02-01" || in.TimePeriod.End != "2026-02-03" || in.Granularity != "DAILY" {
			t.Error(in, err)
			return
		}
		sp := strings.Contains(target, "GetSavingsPlansCoverage")
		scope := in.Filter.Dimensions
		if !sp {
			if !strings.Contains(target, "GetReservationCoverage") || len(in.Filter.And) != 2 || in.Filter.And[1].Dimensions.Key != "SERVICE" || in.Filter.And[1].Dimensions.Values[0] != service {
				t.Error(target, in.Filter)
				return
			}
			scope = in.Filter.And[0].Dimensions
		}
		if scope == nil || scope.Key != "LINKED_ACCOUNT" || scope.Values[0] != "123" {
			t.Error("unscoped request")
			return
		}
		if sp {
			if in.NextToken == "" {
				_, _ = fmt.Fprint(w, `{"SavingsPlansCoverages":[{"TimePeriod":{"Start":"2026-02-01","End":"2026-02-02"},"Coverage":{"SpendCoveredBySavingsPlans":"9","TotalCost":"10"}}],"NextToken":"s"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"SavingsPlansCoverages":[{"TimePeriod":{"Start":"2026-02-02","End":"2026-02-03"},"Coverage":{"SpendCoveredBySavingsPlans":"1","TotalCost":"30"}}]}`)
			return
		}
		if in.NextPageToken == "" {
			_, _ = fmt.Fprint(w, `{"CoveragesByTime":[{"TimePeriod":{"Start":"2026-02-01","End":"2026-02-02"},"Total":{"CoverageHours":{"ReservedHours":"0","TotalRunningHours":"20"}}}],"NextPageToken":"r"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"CoveragesByTime":[{"TimePeriod":{"Start":"2026-02-02","End":"2026-02-03"},"Total":{"CoverageHours":{"ReservedHours":"0","TotalRunningHours":"25"}}}],"Total":{"CoverageHours":{"ReservedHours":"0","TotalRunningHours":"45"}}}`)
	}))
	defer srv.Close()
	p := NewProviderWithConfig(aws.Config{BaseEndpoint: aws.String(srv.URL), Region: "us-east-1", Credentials: aws.AnonymousCredentials{}}, "local")
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	before := core.BilledAPIRequests.Load()
	fetch := func(id string) error {
		_, err := p.CommitmentCoverage(context.Background(), id, d, d.AddDate(0, 0, 2), service)
		return err
	}
	if err := fetch("456"); err == nil || core.BilledAPIRequests.Load() != before {
		t.Fatal("failed to stop at STS account mismatch", err)
	}
	rows, err := p.CommitmentCoverage(context.Background(), "123", d, d.AddDate(0, 0, 2), service)
	if err != nil || len(rows) != 2 || rows[0].Coverage == nil || *rows[0].Coverage != 25 || rows[0].Currency != "USD" || rows[1].Coverage == nil || *rows[1].Coverage != 0 || *rows[1].Eligible != 45 || rows[1].Unit != "hours" || core.BilledAPIRequests.Load()-before != 4 {
		t.Fatal(rows, err)
	}
}

func TestCommitmentEmptyOrIncompleteCoverageIsUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch target := r.Header.Get("X-Amz-Target"); {
		case target == "":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = fmt.Fprint(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>123</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
		case strings.Contains(target, "GetSavingsPlansCoverage"):
			_, _ = fmt.Fprint(w, `{"SavingsPlansCoverages":[]}`)
		default:
			_, _ = fmt.Fprint(w, `{"CoveragesByTime":[{"TimePeriod":{"Start":"2026-02-01","End":"2026-02-02"},"Total":{"CoverageHours":{"ReservedHours":"0","TotalRunningHours":"45"}}}]}`)
		}
	}))
	defer srv.Close()
	p := NewProviderWithConfig(aws.Config{BaseEndpoint: aws.String(srv.URL), Region: "us-east-1", Credentials: aws.AnonymousCredentials{}}, "local")
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	rows, err := p.CommitmentCoverage(context.Background(), "123", d, d.AddDate(0, 0, 2), "Amazon Elastic Compute Cloud - Compute")
	if err != nil || len(rows) != 2 || rows[0].Coverage != nil || rows[1].Coverage != nil || rows[1].Covered != nil {
		t.Fatal(rows, err)
	}
}
