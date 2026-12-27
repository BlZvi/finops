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

func TestAllocationServicePartitions(t *testing.T) {
	if _, err := core.Keys(map[string]string{"allocation_services": "yes"}); err == nil {
		t.Fatal("unexpected service opt-in")
	}
	keys, err := core.Keys(map[string]string{"allocation_services": "true", "owner_key": "Owner", "project_key": "App"})
	if err != nil || !keys.Services {
		t.Fatal(keys, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in costexplorer.GetCostAndUsageInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.GroupBy) != 2 {
			t.Error(in, err)
			return
		}
		first, second := *in.GroupBy[0].Key, *in.GroupBy[1].Key
		a, b, currency, amount, token := "Owner$Lee", "ttl$2d", "EUR", 7, ""
		if first == "App" {
			if second != "SERVICE" || in.GroupBy[1].Type != "DIMENSION" || in.Filter.Dimensions.Values[0] != "123" {
				t.Error("improper scope")
			}
			a, b = "App$blue", "Storage"
			if in.NextPageToken == nil {
				token = `,"NextPageToken":"p2"`
			} else {
				b, currency, amount = "Compute", "USD", 9
			}
		} else {
			if first != "Owner" || second != "ttl" || len(in.Filter.And) != 2 || in.Filter.And[0].Dimensions.Values[0] != "123" || in.Filter.And[1].Dimensions.Key != "SERVICE" {
				t.Error("bad detail grouping")
				return
			}
			if in.Filter.And[1].Dimensions.Values[0] == "Compute" {
				currency, amount = "USD", 10
				if in.NextPageToken == nil {
					token = `,"NextPageToken":"p2"`
				} else {
					a, amount = "Owner$", -1
				}
			}
		}
		_, _ = fmt.Fprintf(w, `{"ResultsByTime":[{"TimePeriod":{"Start":"2026-02-01"},"Groups":[{"Keys":[%q,%q],"Metrics":{"AmortizedCost":{"Amount":"%d","Unit":%q}}}]}]%s}`, a, b, amount, currency, token)
	}))
	defer srv.Close()
	p := NewProviderWithConfig(aws.Config{BaseEndpoint: aws.String(srv.URL), Region: "us-east-1", Credentials: aws.AnonymousCredentials{}}, "local")
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	rows, err := p.CollectAllocations(context.Background(), "123", d, d, keys)
	if err != nil || len(rows) != 3 || rows[0].Service != "Compute" || rows[0].Cost != 10 || rows[0].Currency != "USD" || rows[1].Cost != -1 || rows[1].Tags["owner"] != "" || rows[2].Service != "Storage" || rows[2].Currency != "EUR" || rows[2].Cost != 7 || rows[2].Tags["project"] != "blue" || rows[2].Tags["owner"] != "Lee" || rows[2].Tags["ttl"] != "2d" {
		t.Fatal(rows, err)
	}
}

func TestAllocationServiceFanoutLimit(t *testing.T) {
	var groups []string
	for i := 0; i < 101; i++ {
		groups = append(groups, fmt.Sprintf(`{"Keys":["project$p","service%d"],"Metrics":{"AmortizedCost":{"Amount":"1","Unit":"USD"}}}`, i))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"ResultsByTime":[{"TimePeriod":{"Start":"2026-02-01"},"Groups":[%s]}]}`, strings.Join(groups, ","))
	}))
	defer srv.Close()
	p := NewProviderWithConfig(aws.Config{BaseEndpoint: aws.String(srv.URL), Region: "us-east-1", Credentials: aws.AnonymousCredentials{}}, "local")
	keys, _ := core.Keys(map[string]string{"allocation_services": "true"})
	before := core.BilledAPIRequests.Load()
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if rows, err := p.CollectAllocations(context.Background(), "123", d, d, keys); err == nil || !strings.Contains(err.Error(), "100") || rows != nil || core.BilledAPIRequests.Load()-before != 1 {
		t.Fatal(rows, err)
	}
}
