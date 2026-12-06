package rules

import (
	"strings"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/store"
)

func TestPlanSkipsAccountsWithoutWriteConnection(t *testing.T) {
	accts := []store.Account{
		{Cloud: "aws", ID: "111", WriteConnectionID: "w1", Tags: map[string]string{"env": "prod"}},
		{Cloud: "aws", ID: "222", Tags: map[string]string{"env": "prod"}},
		{Cloud: "azure", ID: "333", WriteConnectionID: "w2"},
	}
	tgt := Target{Clouds: []string{"aws"}, Accounts: []string{"*"}, AccountTags: map[string]string{"env": "prod"}}
	rows := BuildPlan(tgt, accts, func(a store.Account) (string, string) { return "create", "" })
	if len(rows) != 2 || rows[0].AccountID != "111" || rows[0].Action != "create" ||
		rows[1].AccountID != "222" || rows[1].Action != "skipped: no write connection" {
		t.Fatalf("%+v", rows)
	}
	if !strings.Contains(FormatPlan(rows), "skipped: no write connection") {
		t.Fatal("format")
	}
}

func TestParseParamsDefaults(t *testing.T) {
	p, err := ParseParams(store.Rule{Name: "r", Kind: KindBudget, Params: []byte(`{"amount":10}`)})
	if err != nil || p.Currency != "USD" || p.Period != "monthly" || len(p.Thresholds) != 2 {
		t.Fatal(p, err)
	}
	if _, err := ParseParams(store.Rule{Name: "r", Kind: KindBudget, Params: []byte(`{}`)}); err == nil {
		t.Fatal("amount required")
	}
}
