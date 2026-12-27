package iam

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// usedCalls maps each cloud API call made by providers/rules to the permission it needs.
// Source scan below proves each entry is really used, so the table cannot go stale silently.
var usedCalls = []struct {
	cloud, mode, call, action string
	org                       bool
}{
	{"aws", "read", "GetCostAndUsage(", "ce:GetCostAndUsage", false},
	{"aws", "read", "GetAnomalies(", "ce:GetAnomalies", false},
	{"aws", "read", "NewDescribeBudgetsPaginator(", "budgets:ViewBudget", false},
	{"aws", "read", "GetCallerIdentity(", "sts:GetCallerIdentity", false},
	{"aws", "read", "ListAccounts", "organizations:ListAccounts", true},
	{"aws", "write", "CreateBudget(", "budgets:ModifyBudget", false},
	{"aws", "write", "UpdateBudget(", "budgets:ModifyBudget", false},
	{"aws", "write", "DeleteBudget(", "budgets:ModifyBudget", false},
	{"aws", "write", "CreateNotification(", "budgets:ModifyBudget", false},
	{"aws", "write", "DescribeBudget(", "budgets:ViewBudget", false},
	{"aws", "write", "CreateAnomalyMonitor(", "ce:CreateAnomalyMonitor", false},
	{"aws", "write", "CreateAnomalySubscription(", "ce:CreateAnomalySubscription", false},
	{"aws", "write", "UpdateAnomalySubscription(", "ce:UpdateAnomalySubscription", false},
	{"aws", "write", "DeleteAnomalyMonitor(", "ce:DeleteAnomalyMonitor", false},
	{"aws", "write", "DeleteAnomalySubscription(", "ce:DeleteAnomalySubscription", false},
	{"aws", "write", "GetAnomalyMonitors(", "ce:GetAnomalyMonitors", false},
	{"aws", "write", "GetAnomalySubscriptions(", "ce:GetAnomalySubscriptions", false},
	{"aws", "write", "PutObject(", "s3:PutObject", false},
	{"azure", "read", "QueryClient", "Microsoft.CostManagement/query/action", false},
	{"azure", "read", "BudgetsClient", "Microsoft.Consumption/budgets/read", false},
	{"azure", "read", "NewDisksClient(", "Microsoft.Compute/disks/read", false},
	{"azure", "read", "Microsoft.Network/publicIPAddresses", "Microsoft.Network/publicIPAddresses/read", false},
	{"azure", "read", "armsubscriptions", "Microsoft.Resources/subscriptions/read", false},
	{"azure", "read", "NewGetDescendantsPager", "Microsoft.Management/managementGroups/descendants/read", false},
	{"azure", "write", "CreateOrUpdate(", "Microsoft.Consumption/budgets/write", false},
	{"azure", "write", "c.Delete(", "Microsoft.Consumption/budgets/delete", false},
	{"azure", "write", "CreateOrUpdateByScope(", "Microsoft.CostManagement/scheduledActions/write", false},
	{"azure", "write", "DeleteByScope(", "Microsoft.CostManagement/scheduledActions/delete", false},
	{"azure", "write", "GetByScope(", "Microsoft.CostManagement/scheduledActions/read", false},
	{"gcp", "read", "ListBudgets(", "billing.budgets.list", false},
	{"gcp", "read", "NewDisksRESTClient(", "compute.disks.list", false},
	{"gcp", "read", "NewAddressesRESTClient(", "compute.addresses.list", false},
	{"gcp", "read", "GetProjectBillingInfo(", "billing.accounts.get", false},
	{"gcp", "read", "SearchProjects(", "resourcemanager.projects.list", false},
	{"gcp", "read", "GetProject(", "resourcemanager.projects.get", false},
	{"gcp", "write", "CreateBudget(", "billing.budgets.create", false},
	{"gcp", "write", "UpdateBudget(", "billing.budgets.update", false},
	{"gcp", "write", "DeleteBudget(", "billing.budgets.delete", false},
}

func readTree(t *testing.T, dirs ...string) string {
	var sb strings.Builder
	for _, d := range dirs {
		_ = filepath.Walk(filepath.Join("..", d), func(p string, i os.FileInfo, err error) error {
			if err == nil && !i.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				b, _ := os.ReadFile(p)
				sb.Write(b)
			}
			return nil
		})
	}
	if sb.Len() == 0 {
		t.Fatal("no sources read")
	}
	return sb.String()
}

func TestEveryUsedCallHasAction(t *testing.T) {
	read := readTree(t, "providers", "connect")
	write := readTree(t, "rules")
	for _, u := range usedCalls {
		src := read
		if u.mode == "write" {
			src = write
		}
		if !strings.Contains(src, u.call) {
			t.Errorf("%s %s: call %q not found in source; update usedCalls", u.cloud, u.mode, u.call)
			continue
		}
		acts, err := Actions(u.cloud, u.mode, u.org)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(acts, u.action) {
			t.Errorf("%s %s: call %s needs %s, missing from policy", u.cloud, u.mode, u.call, u.action)
		}
	}
}

func TestReaderCannotMutate(t *testing.T) {
	for _, c := range []string{"aws", "azure", "gcp"} {
		acts, _ := Actions(c, "read", true)
		for _, a := range acts {
			verb := a[strings.LastIndexAny(a, ":/.")+1:]
			l := strings.ToLower(verb)
			ok := false
			for _, p := range []string{"get", "list", "describe", "view", "read", "search", "action"} {
				if strings.HasPrefix(l, p) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s reader contains non-read action %s", c, a)
			}
		}
	}
}

func TestRender(t *testing.T) {
	out, err := Render("aws", "read", "json", false)
	if err != nil || !strings.Contains(out, "ce:GetCostAndUsage") || strings.Contains(out, "organizations:") {
		t.Fatal(out, err)
	}
	if _, err := Render("aws", "admin", "json", false); err == nil {
		t.Fatal("bad mode accepted")
	}
}
