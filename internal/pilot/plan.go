// Package pilot validates the managed billing worker and collects its optional
// inventory. It never discovers additional accounts or opens write connections.
package pilot

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/prices"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Target is safe to return in an operator's preflight. Keep credentials,
// billing table paths, custom rates and provider parameters out of the report.
type Target struct {
	Name      string   `json:"name"`
	Cloud     string   `json:"cloud"`
	Account   string   `json:"account"`
	Inventory bool     `json:"inventory"`
	Regions   []string `json:"regions,omitempty"`
	IPs       bool     `json:"unusedIPs,omitempty"`
	Catalog   bool     `json:"publicCatalog,omitempty"`
	Services  bool     `json:"serviceBreakdown"`
}

type Plan struct {
	Worker      string             `json:"worker"`
	Targets     []Target           `json:"targets"`
	Connections []store.Connection `json:"-"`
	specs       map[string]connect.Spec
	rates       []fleet.SKU
	scope       []byte
	// Each catalog is private to this process and serial inventory sweep.
	catalogs map[string]*prices.Cache
	mu       sync.RWMutex
	history  []fleet.Snapshot
	failures map[string]bool
}

var (
	rolePattern   = regexp.MustCompile(`^arn:aws:iam::([0-9]{12}):role/[A-Za-z0-9_+=,.@/-]+$`)
	tablePattern  = regexp.MustCompile(`^[a-z0-9-]+\.[A-Za-z0-9_]+\.[A-Za-z0-9_-]+$`)
	regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
)

func target(f connect.SpecFile) (Target, error) {
	t := Target{Name: f.Name, Cloud: f.Cloud, Services: f.Cloud == "gcp" || strings.TrimSpace(f.Params["allocation_services"]) == "true"}
	for k, flag := range map[string]*bool{"inventory": &t.Inventory, "inventory_ips": &t.IPs, "inventory_catalog": &t.Catalog} {
		switch f.Params[k] {
		case "true":
			*flag = true
		case "", "false":
		default:
			return t, fmt.Errorf("%s must be true or false", k)
		}
	}
	if !t.Inventory && (t.IPs || t.Catalog) {
		return t, fmt.Errorf("enable inventory before requesting IPs or public prices")
	}
	switch f.Cloud {
	case "gcp":
		t.Account = f.Params["project_id"]
		if !tablePattern.MatchString(f.Params["billing_export_table"]) {
			return t, fmt.Errorf("expected project.dataset.table or view for billing_export_table")
		}
		if v := f.Params["max_scan_gb"]; v != "" {
			if n, err := strconv.ParseInt(v, 10, 32); err != nil || n <= 0 {
				return t, fmt.Errorf("expected positive max_scan_gb")
			}
		}
	case "azure":
		t.Account = f.Params["subscription_id"]
	case "aws":
		arn := f.Params["role_arn"]
		parts := rolePattern.FindStringSubmatch(arn)
		if parts == nil {
			return t, fmt.Errorf("expected a member account role ARN")
		}
		t.Account = parts[1]
		if t.IPs {
			return t, fmt.Errorf("unused IP inventory supports Azure and GCP")
		}
		if t.Inventory {
			if len(f.Regions) == 0 {
				return t, fmt.Errorf("AWS inventory requires explicit regions")
			}
			t.Regions = slices.Clone(f.Regions)
			slices.Sort(t.Regions)
			for i, v := range t.Regions {
				if !regionPattern.MatchString(v) || i > 0 && t.Regions[i-1] == v {
					return t, fmt.Errorf("invalid or repeated AWS region %q", v)
				}
			}
		}
	}
	if strings.TrimSpace(t.Account) == "" || strings.TrimSpace(t.Account) != t.Account {
		return t, fmt.Errorf("invalid account identifier")
	}
	return t, nil
}

// New uses exactly the same validation at startup and in the offline CLI.
func New(worker string, files []connect.SpecFile, rates []fleet.SKU) (*Plan, error) {
	rows, err := connect.ManagedAllocations(worker, files)
	if err != nil {
		return nil, err
	}
	p := &Plan{Worker: worker, Connections: rows, specs: map[string]connect.Spec{}, rates: rates, catalogs: map[string]*prices.Cache{}}
	seen := map[[2]string]bool{}
	for i, f := range files {
		t, err := target(f)
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", f.Name, err)
		}
		key := [2]string{t.Cloud, strings.ToLower(t.Account)}
		if seen[key] {
			return nil, fmt.Errorf("duplicate managed target %s/%s", t.Cloud, t.Account)
		}
		seen[key] = true
		spec, err := connect.FromStore(rows[i])
		if err != nil {
			return nil, err
		}
		p.specs[t.Name] = spec
		if t.Catalog {
			p.catalogs[t.Name] = &prices.Cache{}
		}
		p.Targets = append(p.Targets, t)
	}
	slices.SortFunc(p.Targets, func(a, b Target) int { return cmp.Compare(a.Name, b.Name) })
	var enabled []Target
	for _, t := range p.Targets {
		if t.Inventory {
			enabled = append(enabled, t)
		}
	}
	if len(enabled) > 0 {
		p.scope, err = json.Marshal(enabled)
		if err != nil {
			return nil, err
		}
	}
	if len(rates) > 0 {
		if !p.HasInventory() {
			return nil, fmt.Errorf("inventory_rates requires an enabled inventory target")
		}
		if len(p.catalogs) > 0 {
			return nil, fmt.Errorf("choose inventory_rates or inventory_catalog")
		}
		for _, rate := range rates {
			if !slices.Contains([]string{"aws", "gcp", "azure"}, rate.Cloud) || strings.TrimSpace(rate.Location) == "" || strings.TrimSpace(rate.Kind) == "" || strings.TrimSpace(rate.Class) == "" || strings.TrimSpace(rate.Source) == "" {
				return nil, fmt.Errorf("inventory_rates requires a cloud, location, kind, class and source for every rate")
			}
		}
		sample := fleet.Snapshot{AsOf: time.Now(), Source: "price validation"}
		if err := sample.Prepare(rates); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *Plan) HasInventory() bool { return p != nil && len(p.scope) > 0 }
