// Package fleet models point-in-time inventory independently of invoiced charges.
// Monetary values are USD. Missing rates are never treated as free resources.
package fleet

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
)

type Snapshot struct {
	AsOf      time.Time  `json:"asOf"`
	Source    string     `json:"source"`
	Demo      bool       `json:"demo"`
	Resources []Resource `json:"resources"`
	Pods      []Pod      `json:"pods,omitempty"`
	PodAsOf   *time.Time `json:"podAsOf,omitempty"`
}

type Resource struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Cloud          string            `json:"cloud"`
	Account        string            `json:"account"`
	Location       string            `json:"location"`
	Kind           string            `json:"kind"`
	Class          string            `json:"class"`
	State          string            `json:"state"`
	GiB            float64           `json:"gib,omitempty"`
	Created        time.Time         `json:"created"`
	Cluster        string            `json:"cluster,omitempty"`
	Managed        bool              `json:"managed,omitempty"`
	Tags           map[string]string `json:"tags"`
	Defaults       map[string]string `json:"defaults,omitempty"`
	DefaultCreated time.Time         `json:"defaultCreated,omitempty"`
	Hourly         *float64          `json:"hourlyUSD"`
	PriceSource    string            `json:"priceSource,omitempty"`
}

type SKU struct {
	Cloud    string   `json:"cloud" toml:"cloud" yaml:"cloud"`
	Location string   `json:"location" toml:"location" yaml:"location"`
	Kind     string   `json:"kind" toml:"kind" yaml:"kind"`
	Class    string   `json:"class" toml:"class" yaml:"class"`
	Hourly   *float64 `json:"hourlyUSD" toml:"hourlyUSD" yaml:"hourlyUSD"`
	PerGiB   float64  `json:"perGiBHourUSD" toml:"perGiBHourUSD" yaml:"perGiBHourUSD"`
	Discount float64  `json:"discountPct" toml:"discountPct" yaml:"discountPct"`
	Source   string   `json:"source" toml:"source" yaml:"source"`
}

func USD(n float64) *float64 { return &n }

func (s *Snapshot) Prepare(rates []SKU) error {
	if s.AsOf.IsZero() || s.Source == "" {
		return fmt.Errorf("inventory needs asOf and source")
	}
	type key struct{ cloud, location, kind, class string }
	prices := map[key]SKU{}
	for _, p := range rates {
		k := key{p.Cloud, p.Location, p.Kind, p.Class}
		if _, exists := prices[k]; exists || p.Hourly == nil || *p.Hourly < 0 || p.PerGiB < 0 || p.Discount < 0 || p.Discount > 100 || p.Source == "" {
			return fmt.Errorf("duplicate or invalid rate for %v", k)
		}
		prices[k] = p
	}
	ids := map[string]bool{}
	for i := range s.Resources {
		r := &s.Resources[i]
		if !slices.Contains([]string{"gcp", "aws", "azure"}, r.Cloud) || r.Account == "" || r.Kind == "" || r.ID == "" || ids[r.ID] || r.GiB < 0 || r.Hourly != nil && (*r.Hourly < 0 || math.IsNaN(*r.Hourly) || math.IsInf(*r.Hourly, 0)) {
			return fmt.Errorf("invalid or duplicate resource at index %d", i)
		}
		ids[r.ID] = true
		if r.Name == "" {
			r.Name = r.ID
		}
		r.Tags = SelectTags(r.Tags)
		r.Defaults = SelectTags(r.Defaults)
		if p, ok := prices[key{r.Cloud, r.Location, r.Kind, r.Class}]; ok {
			if p.PerGiB > 0 && r.GiB <= 0 {
				return fmt.Errorf("no disk capacity for %s", r.ID)
			}
			r.Hourly = USD((*p.Hourly + p.PerGiB*r.GiB) * (1 - p.Discount/100))
			r.PriceSource = p.Source
		}
		if r.Kind == "VM" {
			switch {
			case r.State == "deallocated" && r.Cloud == "azure" || r.State == "stopped" && r.Cloud != "azure":
				r.Hourly = USD(0)
				r.PriceSource = "Stopped compute"
			case r.State != "running" && (r.State != "stopped" || r.Cloud != "azure"):
				r.Hourly = nil
			}
		}
	}
	return validatePods(s)
}

// Resolve aliases in a fixed order and keep the winning source. A conflict
// never authorizes a lifecycle action. Unrelated cloud labels stay private.
var aliases = map[string][]string{
	"owner":       {"owner", "uc_owner", "created_by", "creator"},
	"project":     {"project", "uc_project", "workload"},
	"ttl":         {"ttl", "uc_ttl", "time_to_live"},
	"expires_at":  {"expires_at", "expiry", "expiration"},
	"team":        {"team", "team_name", "owner_group"},
	"run_id":      {"run_id", "build_id", "build_number", "ci_pipeline_id", "jenkins_build", "test_run"},
	"pipeline":    {"pipeline", "job_name", "ci_project_path"},
	"stack":       {"stack", "environment_id", "deployment_id"},
	"environment": {"environment", "env", "stage"},
	"managed_by":  {"managed_by", "managedby"},
	"cost_center": {"cost_center", "costcenter"},
	"schedule":    {"schedule"},
	"on_expiry":   {"on_expiry"},
	"protected":   {"protected", "do_not_stop"},
}

// SupportedTag reports whether a policy key is a canonical inventory tag.
func SupportedTag(key string) bool { _, ok := aliases[key]; return ok }

var keyReplacer = strings.NewReplacer("-", "_", " ", "_")

func canonical(s string) string {
	return keyReplacer.Replace(strings.ToLower(strings.TrimSpace(s)))
}

func SelectTags(tags map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range tags {
		if strings.TrimSpace(v) == "" {
			continue
		}
		key := canonical(k)
		for _, keys := range aliases {
			if slices.Contains(keys, key) {
				out[k] = strings.TrimSpace(v)
				break
			}
		}
	}
	return out
}

type Attribution struct {
	Tags      map[string]string `json:"tags"`
	Sources   map[string]string `json:"sources"`
	Conflicts []string          `json:"conflicts"`
}

func Resolve(r Resource) Attribution {
	a := Attribution{map[string]string{}, map[string]string{}, []string{}}
	for i, tags := range []map[string]string{r.Tags, r.Defaults} {
		keys := make([]string, 0, len(tags))
		normalized := make(map[string]string, len(tags))
		for key := range tags {
			keys = append(keys, key)
			normalized[key] = canonical(key)
		}
		slices.Sort(keys)
		source := []string{"resource", "inherited"}[i]
		for name, variants := range aliases {
			if i == 1 && a.Tags[name] != "" {
				continue
			}
			for _, variant := range variants {
				for _, k := range keys {
					val := strings.TrimSpace(tags[k])
					if val == "" || normalized[k] != variant {
						continue
					}
					if a.Tags[name] != "" {
						if val != a.Tags[name] && !slices.Contains(a.Conflicts, name) {
							a.Conflicts = append(a.Conflicts, name)
						}
						continue
					}
					a.Tags[name] = val
					a.Sources[name] = source + ":" + k
				}
			}
		}
	}
	// Resource TTLs take precedence over inherited dates.
	if strings.HasPrefix(a.Sources["ttl"], "resource:") && strings.HasPrefix(a.Sources["expires_at"], "inherited:") {
		delete(a.Tags, "expires_at")
		delete(a.Sources, "expires_at")
	}
	if a.Tags["ttl"] != "" && a.Tags["expires_at"] != "" && a.Tags["ttl"] != a.Tags["expires_at"] && strings.Split(a.Sources["ttl"], ":")[0] == strings.Split(a.Sources["expires_at"], ":")[0] {
		a.Conflicts = append(a.Conflicts, "expiry policy")
	}
	if a.Tags["expires_at"] != "" {
		a.Tags["ttl"] = a.Tags["expires_at"]
		a.Sources["ttl"] = a.Sources["expires_at"]
	}
	slices.Sort(a.Conflicts)
	return a
}

type Row struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Cloud    string    `json:"cloud"`
	Account  string    `json:"account"`
	Location string    `json:"location"`
	Kind     string    `json:"kind"`
	Class    string    `json:"class"`
	State    string    `json:"state"`
	GiB      float64   `json:"gib,omitempty"`
	Created  time.Time `json:"created"`
	Cluster  string    `json:"cluster,omitempty"`
	Managed  bool      `json:"managed"`
	Attribution
	Status        string   `json:"status"`
	Expires       string   `json:"expires,omitempty"`
	Hourly        *float64 `json:"hourlyUSD"`
	PriceSource   string   `json:"priceSource"`
	Run           *float64 `json:"runUSD"`
	Planned       *float64 `json:"plannedUSD"`
	Optimized     *float64 `json:"optimizedUSD"`
	Finding       string   `json:"finding,omitempty"`
	MonthlySaving *float64 `json:"possibleMonthlyUSD,omitempty"`
	Blocked       []string `json:"blocked"`
}

type Coverage struct {
	Total        int     `json:"total"`
	Direct       int     `json:"direct"`
	Inherited    int     `json:"inherited"`
	Missing      int     `json:"missing"`
	MissingUSD   float64 `json:"missingUSD"`
	InheritedUSD float64 `json:"inheritedUSD"`
}

type Forecast struct {
	AsOf      time.Time           `json:"asOf"`
	End       time.Time           `json:"end"`
	Source    string              `json:"source"`
	Demo      bool                `json:"demo"`
	Count     int                 `json:"count"`
	Unpriced  int                 `json:"unpriced"`
	Run       float64             `json:"runUSD"`
	Planned   float64             `json:"plannedUSD"`
	Optimized float64             `json:"optimizedUSD"`
	Review    float64             `json:"reviewUSD"`
	BudgetAt  *time.Time          `json:"budgetAt,omitempty"`
	Coverage  map[string]Coverage `json:"coverage"`
}

func businessHours(start, end time.Time) float64 {
	var total float64
	for d := allocation.Midnight(start); d.Before(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Sunday || d.Weekday() == time.Saturday {
			continue
		}
		a, b := d.Add(9*time.Hour), d.Add(17*time.Hour)
		if a.Before(start) {
			a = start
		}
		if b.After(end) {
			b = end
		}
		total += max(0, b.Sub(a).Hours())
	}
	return total
}

func model(r Resource, start time.Time, period allocation.Horizon) Row {
	a := Resolve(r)
	anchor := r.Created
	if strings.HasPrefix(a.Sources["ttl"], "inherited:") {
		anchor = r.DefaultCreated
	}
	if a.Tags["expires_at"] != "" {
		anchor = time.Time{}
	}
	rate := allocation.Rate{Group: allocation.Group{TTL: a.Tags["ttl"]}, Anchor: anchor, Unpriced: r.Hourly == nil}
	if r.Hourly != nil {
		rate.Hourly = *r.Hourly
	}
	est := allocation.Project(start, []allocation.Horizon{period}, []allocation.Rate{rate}).Lines[0]
	row := Row{ID: r.ID, Name: r.Name, Cloud: r.Cloud, Account: r.Account, Kind: r.Kind, Class: r.Class, Location: r.Location, State: r.State, Created: r.Created, GiB: r.GiB, Cluster: r.Cluster, Managed: r.Managed || r.Cluster != "" || a.Tags["managed_by"] != "", Attribution: a, Hourly: r.Hourly, PriceSource: r.PriceSource, Status: est.Status, Expires: est.Expires}
	if len(a.Conflicts) > 0 && (slices.Contains(a.Conflicts, "ttl") || slices.Contains(a.Conflicts, "expires_at") || slices.Contains(a.Conflicts, "expiry policy")) {
		row.Status = "conflict"
		row.Expires = ""
	}
	switch {
	case (r.Kind == "Disk" || r.Kind == "IP") && r.State == "unattached":
		row.Finding = "Unattached disk"
		if r.Kind == "IP" {
			row.Finding = "Unused static IPv4"
		}
		if r.Hourly != nil {
			row.MonthlySaving = USD(730 * *r.Hourly)
		}
	case r.Cloud == "azure" && r.Kind == "VM" && r.State == "stopped":
		row.Finding = "Stopped but allocated"
	case row.Status == "expired" && r.Hourly != nil && *r.Hourly > 0:
		row.Finding = "Past TTL"
	case r.Cloud == "aws" && r.Kind == "Disk" && r.State == "attached" && strings.Split(r.Class, "/")[0] == "gp2" && !strings.Contains(r.Class, "/special-zone") && r.GiB > 0:
		row.Finding, row.MonthlySaving = GP3Review(int(r.GiB), r.Location == "us-east-1")
	}
	row.Blocked = blockers(row)
	// A child may refine its reporting tags, but may never opt out of a
	// parent's protection or turn a production project into a test target.
	parentAllows := true
	if len(r.Defaults) != 0 {
		parent := Resolve(Resource{Tags: r.Defaults})
		env := parent.Tags["environment"]
		if parent.Tags["protected"] != "" && parent.Tags["protected"] != "false" ||
			env != "" && !slices.Contains([]string{"dev", "test", "sqa"}, env) ||
			parent.Tags["on_expiry"] != "" && parent.Tags["on_expiry"] != "stop" ||
			len(parent.Conflicts) != 0 {
			parentAllows = false
			row.Blocked = append(row.Blocked, "Parent policy does not allow stopping")
		}
	}
	if r.Hourly != nil {
		end := period.End
		if row.Expires != "" {
			t, _ := time.Parse(time.RFC3339Nano, row.Expires)
			if t.Before(end) {
				end = t
			}
		}
		row.Run = USD(*r.Hourly * period.End.Sub(start).Hours())
		hours := max(0, end.Sub(start).Hours())
		if r.Kind == "VM" && a.Tags["schedule"] == "business-hours" {
			hours = businessHours(start, end)
		}
		row.Planned = USD(*r.Hourly * hours)
		// The optimization case is hypothetical. A detached disk may contain
		// valuable data. It is never automatically deleted.
		row.Optimized = USD(*row.Planned)
		// Replacing an attached volume with gp3 does not eliminate its cost.
		if row.Finding != "" && (r.Kind == "VM" || r.State == "unattached") && !row.Managed && parentAllows && len(a.Conflicts) == 0 && a.Tags["protected"] == "false" && slices.Contains([]string{"dev", "test", "sqa"}, a.Tags["environment"]) {
			row.Optimized = USD(0)
		}
	}
	return row
}

func blockers(r Row) []string {
	b := []string{}
	if r.Kind != "VM" || r.State != "running" {
		b = append(b, "Only running VMs qualify")
	}
	if r.Managed {
		b = append(b, "Managed workload")
	}
	if r.Status != "expired" {
		b = append(b, "No expired finite TTL")
	}
	if len(r.Conflicts) > 0 {
		b = append(b, "Conflicting tags")
	}
	if !slices.Contains([]string{"dev", "test", "sqa"}, r.Tags["environment"]) {
		b = append(b, "Outside development and test")
	}
	if r.Tags["protected"] != "false" {
		b = append(b, "Explicit protected=false required")
	}
	if r.Tags["on_expiry"] != "stop" {
		b = append(b, "No stop opt-in")
	}
	for _, k := range []string{"owner", "environment", "protected", "on_expiry", "ttl"} {
		if !strings.HasPrefix(r.Sources[k], "resource:") {
			b = append(b, "Direct "+k+" required")
		}
	}
	return b
}

func (s Snapshot) Analyze(label string, budget float64, filters map[string]string) (Forecast, []Row, error) {
	periods, err := allocation.Horizons(s.AsOf, []string{label})
	if err != nil || periods[0].End.After(s.AsOf.AddDate(5, 0, 0)) {
		return Forecast{}, nil, fmt.Errorf("choose a positive horizon up to five years such as 24h, 7d, 2w, 1mo or 1y")
	}
	period := periods[0]
	f := Forecast{AsOf: s.AsOf, End: period.End, Source: s.Source, Demo: s.Demo, Coverage: map[string]Coverage{}}
	rows := []Row{}
	for _, r := range s.Resources {
		if id := filters["id"]; id != "" && id != r.ID {
			continue
		}
		row := model(r, s.AsOf, period)
		fields := map[string]string{"cloud": r.Cloud, "account": r.Account, "kind": r.Kind, "id": r.ID, "state": r.State, "status": row.Status}
		match := true
		for key, val := range filters {
			got, ok := fields[key]
			if !ok {
				got = row.Tags[key]
			}
			if (val != "" || key == "owner") && got != val {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		f.Count++
		rows = append(rows, row)
		cost := 0.0
		if row.Run == nil {
			f.Unpriced++
		} else {
			cost = *row.Run
			f.Run += cost
			f.Planned += *row.Planned
			f.Optimized += *row.Optimized
			if row.Finding != "" {
				f.Review += cost
			}
		}
		for key := range aliases {
			c := f.Coverage[key]
			c.Total++
			switch {
			case row.Tags[key] == "":
				c.Missing++
				c.MissingUSD += cost
			case strings.HasPrefix(row.Sources[key], "resource:"):
				c.Direct++
			default:
				c.Inherited++
				c.InheritedUSD += cost
			}
			f.Coverage[key] = c
		}
	}
	if budget > 0 && f.Run >= budget && f.Unpriced == 0 {
		at := s.AsOf.Add(time.Duration(float64(f.End.Sub(s.AsOf)) * (budget / f.Run)))
		f.BudgetAt = &at
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		if a.Run == nil && b.Run != nil {
			return 1
		}
		if a.Run != nil && b.Run == nil {
			return -1
		}
		if a.Run != nil && *a.Run != *b.Run {
			if *a.Run > *b.Run {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return f, rows, nil
}
