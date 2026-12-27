// Package insights compares point-in-time resources with observed usage and billing data.
package insights

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Policies can vary between accounts. Account entries replace the default
// rule, so e.g. production may explicitly allow permanent infrastructure.
type Policy struct {
	Rule
	Accounts map[string]Rule `json:"accounts,omitempty"`
}
type Rule struct {
	Required       []string `json:"required,omitempty"`
	MaxTTLHours    int      `json:"maxTTLHours,omitempty"`
	AllowInherited bool     `json:"allowInherited,omitempty"`
}

func (p Policy) Validate() error {
	validate := func(x Rule) error {
		if x.MaxTTLHours < 0 || x.MaxTTLHours > 24*36525 {
			return fmt.Errorf("maxTTLHours outside 0-876600")
		}
		for i, k := range x.Required {
			if !fleet.SupportedTag(k) || slices.Contains(x.Required[:i], k) {
				return fmt.Errorf("unknown or repeated tag %q", k)
			}
		}
		return nil
	}
	if err := validate(p.Rule); err != nil {
		return err
	}
	for account, r := range p.Accounts {
		if strings.TrimSpace(account) == "" {
			return fmt.Errorf("missing account for policy")
		}
		if err := validate(r); err != nil {
			return fmt.Errorf("policy %s: %w", account, err)
		}
	}
	return nil
}
func Check(asOf time.Time, r fleet.Row, p Policy) []string {
	rule, ok := p.Accounts[r.Account]
	if !ok {
		rule = p.Rule
	}
	if len(rule.Required) == 0 {
		rule.Required = []string{"owner", "project", "ttl"}
	}
	issues := []string{}
	for _, k := range rule.Required {
		if r.Tags[k] == "" {
			issues = append(issues, "Missing "+k)
		} else if !rule.AllowInherited && !strings.HasPrefix(r.Sources[k], "resource:") {
			issues = append(issues, "Inherited "+k)
		}
	}
	for _, k := range r.Conflicts {
		issues = append(issues, "Conflicting "+k)
	}
	if r.Status == "invalid" {
		issues = append(issues, "Invalid TTL or unknown creation time")
	}
	if rule.MaxTTLHours > 0 {
		end, err := time.Parse(time.RFC3339Nano, r.Expires)
		if err != nil {
			issues = append(issues, "Finite expiry required")
		} else if r.Created.IsZero() || r.Created.After(asOf) || strings.HasPrefix(r.Sources["ttl"], "inherited:") {
			issues = append(issues, "Cannot verify original lifetime")
		} else if end.After(r.Created.Add(time.Duration(rule.MaxTTLHours) * time.Hour)) {
			issues = append(issues, fmt.Sprintf("Lifetime exceeds %dh", rule.MaxTTLHours))
		}
	}
	return issues
}

type Score struct {
	Cloud      string  `json:"cloud"`
	Account    string  `json:"account"`
	Team       string  `json:"team"`
	Total      int     `json:"total"`
	Passing    int     `json:"passing"`
	PricedUSD  float64 `json:"pricedUSD"`
	MissingUSD float64 `json:"noncompliantUSD"`
	Unpriced   int     `json:"unpriced"`
}
type Violation struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Owner   string   `json:"owner"`
	Reasons []string `json:"reasons"`
	Cost    *float64 `json:"runUSD"`
}
type Group struct {
	Cloud       string   `json:"cloud"`
	Account     string   `json:"account"`
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	Stack       string   `json:"stack"`
	Pipeline    string   `json:"pipeline,omitempty"`
	Run         string   `json:"run,omitempty"`
	IDs         []string `json:"ids"`
	Owners      []string `json:"owners"`
	FirstExpiry string   `json:"firstExpiry,omitempty"`
	NoExpiry    int      `json:"noExpiry"`
	Unpriced    int      `json:"unpriced"`
	RunUSD      float64  `json:"runUSD"`
	PlannedUSD  float64  `json:"plannedUSD"`
}

type Governance struct {
	Accounts     []Score     `json:"accounts"`
	Teams        []Score     `json:"teams"`
	Issues       []Violation `json:"issues"`
	Environments []Group     `json:"environments"`
	Runs         []Group     `json:"runs"`
}

func Summarize(asOf time.Time, rows []fleet.Row, p Policy) Governance {
	g := Governance{[]Score{}, []Score{}, []Violation{}, []Group{}, []Group{}}
	teams := map[[3]string]int{}
	groups := map[[7]string]int{}
	for _, r := range rows {
		reasons := Check(asOf, r, p)
		if len(reasons) > 0 {
			g.Issues = append(g.Issues, Violation{r.ID, r.Name, r.Tags["owner"], reasons, r.Run})
		}
		for _, team := range []bool{false, true} {
			list := &g.Accounts
			name := ""
			if team {
				list = &g.Teams
				name = r.Tags["team"]
				if name == "" {
					name = "Unassigned"
				}
			}
			k := [3]string{r.Cloud, r.Account, name}
			i, ok := teams[k]
			if !ok {
				i = len(*list)
				teams[k] = i
				*list = append(*list, Score{Cloud: r.Cloud, Account: r.Account, Team: name})
			}
			s := &(*list)[i]
			s.Total++
			if len(reasons) == 0 {
				s.Passing++
			}
			if r.Run != nil {
				s.PricedUSD += *r.Run
				if len(reasons) != 0 {
					s.MissingUSD += *r.Run
				}
			} else {
				s.Unpriced++
			}
		}
		for _, run := range []bool{false, true} {
			list := &g.Environments
			k := [7]string{r.Cloud, r.Account, r.Tags["project"], r.Tags["environment"], r.Tags["stack"]}
			if run {
				if r.Tags["run_id"] == "" {
					continue
				}
				list = &g.Runs
				k[5], k[6] = r.Tags["pipeline"], r.Tags["run_id"]
			}
			i, ok := groups[k]
			if !ok {
				i = len(*list)
				groups[k] = i
				*list = append(*list, Group{Cloud: k[0], Account: k[1], Project: k[2], Environment: k[3], Stack: k[4], Pipeline: k[5], Run: k[6], Owners: []string{}})
			}
			a := &(*list)[i]
			a.IDs = append(a.IDs, r.ID)
			if name := r.Tags["owner"]; name != "" && !slices.Contains(a.Owners, name) {
				a.Owners = append(a.Owners, name)
			}
			if r.Expires == "" {
				a.NoExpiry++
			} else if a.FirstExpiry == "" || r.Expires < a.FirstExpiry {
				a.FirstExpiry = r.Expires
			}
			if r.Run == nil {
				a.Unpriced++
			} else {
				a.RunUSD += *r.Run
				a.PlannedUSD += *r.Planned
			}
		}
	}
	return g
}
