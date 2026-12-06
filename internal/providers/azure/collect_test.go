package azure

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"
)

func TestParseUsageByColumnName(t *testing.T) {
	names := []string{"Cost", "UsageDate", "ServiceName", "ResourceLocation", "Currency"}
	var cols []*armcostmanagement.QueryColumn
	for _, n := range names {
		n := n
		cols = append(cols, &armcostmanagement.QueryColumn{Name: &n})
	}
	rows := [][]any{{12.5, float64(20250102), "Virtual Machines", "westeurope", "EUR"}}
	got, err := parseUsage(cols, rows, "")
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	r := got[0]
	if r.Cost != 12.5 || r.Day.Format("2006-01-02") != "2025-01-02" || r.Service != "Virtual Machines" || r.Region != "westeurope" || r.Currency != "EUR" {
		t.Fatalf("%+v", r)
	}
}

func TestParseUsageTagPass(t *testing.T) {
	names := []string{"Cost", "UsageDate", "ServiceName", "TagValue", "Currency"}
	var cols []*armcostmanagement.QueryColumn
	for _, n := range names {
		n := n
		cols = append(cols, &armcostmanagement.QueryColumn{Name: &n})
	}
	got, err := parseUsage(cols, [][]any{{1.0, float64(20250102), "SQL", "Environment$prod", "USD"}}, "Environment")
	if err != nil || got[0].UsageType != "tag:Environment" || got[0].Tags["Environment"] != "prod" {
		t.Fatal(got, err)
	}
}
