package azure

import (
	"testing"

	cm "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"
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
