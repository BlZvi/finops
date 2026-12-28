// Package rules is the write path: it applies budgets, anomaly monitors and report
// exports to target accounts using write-mode connections.
package rules

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/BlZvi/finops/internal/store"
)

// Kinds.
const (
	KindBudget       = "budget"
	KindAnomalyMon   = "anomaly_monitor"
	KindReportExport = "report_export"
	ManagedByTag     = "managed-by"
	// Keep this legacy value aligned with existing IAM conditions and deployed resources.
	ManagedByValue    = "finops-dashboard"
	StatusAppManaged  = "app_managed"
	StatusApplied     = "applied"
	StatusUnsupported = "unsupported"
)

// Target selects accounts.
type Target struct {
	Clouds      []string          `json:"clouds"`
	Accounts    []string          `json:"accounts"`
	AccountTags map[string]string `json:"account_tags"`
}

// Params are the kind-specific parameters (union of all kinds).
type Params struct {
	Amount            float64   `json:"amount"`
	Currency          string    `json:"currency"`
	Period            string    `json:"period"`
	Thresholds        []float64 `json:"thresholds"`
	ForecastThreshold float64   `json:"forecast_threshold"`
	Emails            []string  `json:"emails"`
	NotifyChannel     string    `json:"notify_channel"`
	MinImpact         float64   `json:"min_impact"`
	PubsubTopic       string    `json:"pubsub_topic"`
	Formats           []string  `json:"formats"`
	Schedule          string    `json:"schedule"`
	Bucket            string    `json:"bucket"`
	StorageAccount    string    `json:"storage_account"`
	Container         string    `json:"container"`
}

// File is the YAML rule document.
type File struct {
	Name    string         `yaml:"name" json:"name"`
	Kind    string         `yaml:"kind" json:"kind"`
	Target  map[string]any `yaml:"target" json:"target"`
	Params  map[string]any `yaml:"params" json:"params"`
	Enabled *bool          `yaml:"enabled" json:"enabled"`
}

// Load reads a rule file (YAML or JSON) into a store.Rule.
func Load(path string) (store.Rule, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return store.Rule{}, err
	}
	var f File
	if err := yaml.Unmarshal(b, &f); err != nil { // YAML is a superset of JSON
		return store.Rule{}, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	switch f.Kind {
	case KindBudget, KindAnomalyMon, KindReportExport:
	default:
		return store.Rule{}, fmt.Errorf("rule %q: invalid kind %q (budget|anomaly_monitor|report_export)", f.Name, f.Kind)
	}
	if f.Name == "" {
		return store.Rule{}, fmt.Errorf("rule requires name")
	}
	t, _ := json.Marshal(f.Target)
	p, _ := json.Marshal(f.Params)
	if f.Target == nil {
		t = []byte("{}")
	}
	if f.Params == nil {
		p = []byte("{}")
	}
	en := true
	if f.Enabled != nil {
		en = *f.Enabled
	}
	r := store.Rule{ID: uuid.NewString(), Name: f.Name, Kind: f.Kind, Target: t, Params: p, Enabled: en}
	if _, err := ParseParams(r); err != nil {
		return r, err
	}
	return r, nil
}

// ParseParams decodes and validates a rule's params.
func ParseParams(r store.Rule) (Params, error) {
	var p Params
	if err := json.Unmarshal(r.Params, &p); err != nil {
		return p, fmt.Errorf("rule %s params: %w", r.Name, err)
	}
	switch r.Kind {
	case KindBudget:
		if p.Amount <= 0 {
			return p, fmt.Errorf("rule %s: budget requires params.amount > 0", r.Name)
		}
		if len(p.Thresholds) == 0 {
			p.Thresholds = []float64{80, 100}
		}
		if p.Currency == "" {
			p.Currency = "USD"
		}
		if p.Period == "" {
			p.Period = "monthly"
		}
		if p.Period != "monthly" && p.Period != "quarterly" && p.Period != "annually" {
			return p, fmt.Errorf("rule %s: invalid period %q", r.Name, p.Period)
		}
	case KindAnomalyMon:
		if p.MinImpact <= 0 {
			p.MinImpact = 100
		}
	case KindReportExport:
		if len(p.Formats) == 0 {
			p.Formats = []string{"json", "pdf"}
		}
		if p.Schedule == "" {
			p.Schedule = "0 6 1 * *"
		}
	}
	return p, nil
}

// ParseTarget decodes a rule's target.
func ParseTarget(r store.Rule) (Target, error) {
	var t Target
	err := json.Unmarshal(r.Target, &t)
	return t, err
}

// ResourceName is the name of every created cloud resource.
func ResourceName(rule string) string { return "finops-" + rule }

// Match returns accounts selected by the target, split by presence of a write connection.
func (t Target) Match(all []store.Account) (writable, skipped []store.Account) {
	for _, a := range all {
		if len(t.Clouds) > 0 && !contains(t.Clouds, a.Cloud) {
			continue
		}
		if len(t.Accounts) > 0 && !contains(t.Accounts, "*") && !contains(t.Accounts, a.ID) {
			continue
		}
		ok := true
		for k, v := range t.AccountTags {
			if a.Tags[k] != v {
				ok = false
			}
		}
		if !ok {
			continue
		}
		if a.WriteConnectionID == "" {
			skipped = append(skipped, a)
		} else {
			writable = append(writable, a)
		}
	}
	return
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// PlanRow is one line of a plan or apply result.
type PlanRow struct {
	Cloud, AccountID, Action, Detail string
}

// SkipNoWrite is the action text for accounts without a write connection.
const SkipNoWrite = "skipped: no write connection"

// BuildPlan produces rows for matched accounts. action is called for writable accounts only.
func BuildPlan(t Target, all []store.Account, action func(a store.Account) (string, string)) []PlanRow {
	w, s := t.Match(all)
	var rows []PlanRow
	for _, a := range w {
		act, det := action(a)
		rows = append(rows, PlanRow{a.Cloud, a.ID, act, det})
	}
	for _, a := range s {
		rows = append(rows, PlanRow{a.Cloud, a.ID, SkipNoWrite, ""})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Cloud != rows[j].Cloud {
			return rows[i].Cloud < rows[j].Cloud
		}
		return rows[i].AccountID < rows[j].AccountID
	})
	return rows
}

// FormatPlan renders rows as a text table.
func FormatPlan(rows []PlanRow) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%-6s %-24s %s\n", "CLOUD", "ACCOUNT", "ACTION")
	for _, r := range rows {
		line := r.Action
		if r.Detail != "" {
			line += " (" + r.Detail + ")"
		}
		fmt.Fprintf(&sb, "%-6s %-24s %s\n", r.Cloud, r.AccountID, line)
	}
	return sb.String()
}
