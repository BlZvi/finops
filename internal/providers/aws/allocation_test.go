package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAllocationPartitionsWithPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in costexplorer.GetCostAndUsageInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if aws.ToString(in.TimePeriod.End) != "2026-02-02" {
			t.Error(in.TimePeriod)
		}
		keys, amount, next := "", 0, ""
		if len(in.GroupBy) == 1 {
			if aws.ToString(in.GroupBy[0].Key) != "project" || in.Filter.Dimensions.Values[0] != "123" {
				t.Error("incorrect scope")
			}
			keys, amount = `"project$blue"`, 15
			if in.NextPageToken == nil {
				next = `,"NextPageToken":"more"`
			} else {
				keys, amount = `"project$"`, 7
			}
		} else {
			if len(in.Filter.And) != 2 || aws.ToString(in.GroupBy[0].Key) != "owner" || aws.ToString(in.GroupBy[1].Key) != "ttl" {
				t.Error("missing filter")
				return
			}
			part := in.Filter.And[1]
			if part.Not != nil {
				if part.Not.Tags.Values[0] != "blue" {
					t.Error("bad complement")
				}
				keys, amount = `"owner$","ttl$"`, 7
			} else {
				if part.Tags.Values[0] != "blue" {
					t.Error("bad filter")
				}
				keys, amount = `"owner$Max","ttl$2d"`, 15
			}
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = fmt.Fprintf(w, `{"ResultsByTime":[{"TimePeriod":{"Start":"2026-02-01"},"Groups":[{"Keys":[%s],"Metrics":{"AmortizedCost":{"Amount":"%d","Unit":"USD"}}}]}]%s}`, keys, amount, next)
	}))
	defer srv.Close()
	p := NewProviderWithConfig(aws.Config{BaseEndpoint: aws.String(srv.URL), Region: "us-east-1", Credentials: aws.AnonymousCredentials{}}, "local")
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	k, _ := core.Keys(nil)
	rows, err := p.CollectAllocations(context.Background(), "123", d, d, k)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows[0].Tags["owner"] != "Max" || rows[0].Tags["project"] != "blue" || rows[0].Tags["ttl"] != "2d" || rows[0].Cost != 15 || rows[1].Cost != 7 || rows[1].Tags["project"] != "" {
		t.Fatal(rows)
	}
}
