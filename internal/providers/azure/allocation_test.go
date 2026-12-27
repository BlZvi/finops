package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	cm "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAllocationMatchesResourceNotCost(t *testing.T) {
	groups := resourceTags{}
	add := func(key string, rows ...[]any) {
		page := &cm.QueryProperties{Rows: rows}
		for _, n := range []string{"UsageDate", "ResourceId", "TagValue", "PreTaxCost", "Currency"} {
			page.Columns = append(page.Columns, &cm.QueryColumn{Name: &n})
		}
		if err := groups.add(page, key, key); err != nil {
			t.Fatal(err)
		}
	}
	row := func(id, tag string, cost float64) []any { return []any{float64(20260402), id, tag, cost, "EUR"} }
	add("owner", row("a", "Max", 10), row("b", "Lee", 10), row("c", "Eve", 10))
	add("project", row("B", "blue", 10), row("a", "red", 10), row("c", "green", 9))
	add("ttl", row("a", "7d", 10), row("b", "3d", 6))
	add("ttl", row("b", "9d", 4))
	rows := groups.rows()
	if len(rows) != 3 {
		t.Fatal(rows)
	}
	for _, r := range rows {
		want := map[string]string{"Max": "red/7d", "Lee": "blue/", "Eve": "/"}[r.Tags["owner"]]
		if r.Tags["project"]+"/"+r.Tags["ttl"] != want || r.Cost != 10 || r.Currency != "EUR" {
			t.Fatal(r)
		}
	}
}

func TestAllocationMissingColumns(t *testing.T) {
	if err := (resourceTags{}).add(&cm.QueryProperties{Rows: [][]any{{1}}}, "ttl", "ttl"); err == nil {
		t.Fatal("accepted invalid result")
	}
}

func TestAllocationServicePagesAndOptIn(t *testing.T) {
	servicePages := 0
	p := fakeAzure(func(url, body string) (int, string) {
		var def cm.QueryDefinition
		if err := json.Unmarshal([]byte(body), &def); err != nil || !strings.Contains(url, "/subscriptions/sub/") || len(def.Dataset.Grouping) != 2 || *def.Dataset.Grouping[0].Name != "ResourceId" {
			t.Fatal(url, body, err)
		}
		key := *def.Dataset.Grouping[1].Name
		next, column, amount := "", "TagValue", 10
		value := map[string]string{"owner": "Lee", "project": "blue", "ttl": "3d"}[key]
		if key == "ServiceName" {
			servicePages++
			if *def.Dataset.Grouping[1].Type != cm.QueryColumnTypeDimension {
				t.Fatal(body)
			}
			column, value, amount = "ServiceName", "Compute", 12
			next = "https://management.azure.com/subscriptions/sub/page2"
			if strings.Contains(url, "page2") {
				value, amount, next = "Storage", -2, ""
			}
		}
		return 200, fmt.Sprintf(`{"properties":{"nextLink":%q,"columns":[{"name":"Cost"},{"name":"UsageDate"},{"name":"ResourceId"},{"name":%q},{"name":"Currency"}],"rows":[[%d,20260301,"A",%q,"EUR"]]}}`, next, column, amount, value)
	})
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	keys, _ := core.Keys(nil)
	rows, err := p.CollectAllocations(context.Background(), "sub", d, d, keys)
	if err != nil || len(rows) != 1 || rows[0].Service != "All services" || servicePages != 0 {
		t.Fatal(rows, err)
	}
	keys.Services = true
	rows, err = p.CollectAllocations(context.Background(), "sub", d, d, keys)
	if err != nil || len(rows) != 2 || servicePages != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.Cost != map[string]float64{"Compute": 12, "Storage": -2}[row.Service] || row.Currency != "EUR" || row.Tags["project"] != "blue" || row.Tags["owner"] != "Lee" || row.Tags["ttl"] != "3d" {
			t.Fatal(rows)
		}
	}
}

func TestAllocationAmbiguousServiceOrMismatch(t *testing.T) {
	d := resourceDay{id: "one", currency: "USD"}
	groups := resourceTags{d: {"owner": {"Lee": 5, "Kay": 5}, "service": {"SQL": 5, "Compute": 5}}}
	if err := groups.reconcileServices(); err != nil {
		t.Fatal(err)
	}
	rows := groups.rows()
	if len(rows) != 2 || rows[0].Service != "Unknown service" || rows[1].Service != "Unknown service" || rows[0].Tags["owner"] == rows[1].Tags["owner"] {
		t.Fatal(rows)
	}
	groups[d]["service"]["SQL"] = 4
	if groups.reconcileServices() == nil {
		t.Fatal("accepted unmatched service totals")
	}
}
