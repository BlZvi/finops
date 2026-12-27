package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/commitments"
	"github.com/BlZvi/finops-dashboard/internal/dashboard"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
	"github.com/BlZvi/finops-dashboard/internal/pilot"
	"github.com/BlZvi/finops-dashboard/internal/store"
	"github.com/spf13/cobra"
)

type monitorOptions struct {
	directory, policy, usage, savings, commitments, viewers string
	managed                                                 *pilot.Plan
}

func (m *monitorOptions) flags(c *cobra.Command) {
	f := c.Flags()
	f.StringVar(&m.directory, "history-dir", "", "read the latest 366 snapshot-*.json files on refresh")
	f.StringVar(&m.policy, "policy", "", "inventory tag rules JSON")
	f.StringVar(&m.usage, "usage", "", "hourly utilization and smaller SKU candidates JSON")
	f.StringVar(&m.savings, "remediations", "", "savings ledger JSON")
	f.StringVar(&m.commitments, "commitments", "", "discount coverage file from finops commitments")
	f.StringVar(&m.viewers, "viewers", "", "owner logins JSON, for loopback dashboard behind TLS or local use")
	c.MarkFlagsMutuallyExclusive("inventory", "history-dir")
}
func strictJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(v); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return fmt.Errorf("unexpected trailing data in %s", path)
	}
	return nil
}

type viewer struct {
	Owner         string  `json:"owner"`
	PasswordEnv   string  `json:"passwordEnv"`
	MonthlyBudget float64 `json:"monthlyBudgetUSD,omitempty"`
	password      string
}

func readViewers(path string) (map[string]viewer, error) {
	if path == "" {
		return nil, nil
	}
	all := map[string]viewer{}
	if err := strictJSON(path, &all); err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("empty viewer configuration")
	}
	for id, v := range all {
		if v.MonthlyBudget < 0 {
			return nil, fmt.Errorf("viewer %q has a negative monthly budget", id)
		}
		v.password = os.Getenv(v.PasswordEnv)
		if strings.TrimSpace(id) == "" || strings.Contains(id, ":") || strings.TrimSpace(v.Owner) == "" || len(v.password) < 16 {
			return nil, fmt.Errorf("viewer %q needs an owner and a password environment variable of at least 16 characters", id)
		}
		all[id] = v
	}
	return all, nil
}

func (m monitorOptions) handler(addr string, load dashboard.Loader, history dashboard.HistoryLoader, snap *fleet.Snapshot, demo bool) (http.Handler, error) {
	viewers, err := readViewers(m.viewers)
	if err != nil {
		return nil, err
	}
	if len(viewers) > 0 {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return nil, errors.New("--viewers requires binding to a loopback IP. Use a TLS reverse proxy for remote access")
		}
	}
	var d dashboard.Data
	if snap != nil {
		d.Snapshots = []fleet.Snapshot{*snap}
	} else if demo && m.directory == "" {
		now := time.Now().UTC()
		d.Snapshots, d.Usage, d.Ledger = insights.Demo(now)
		d.DemoLedger = true
		report := commitments.Demo(now)
		d.Commitments = &report
	}
	if m.policy != "" {
		if err := strictJSON(m.policy, &d.Policy); err != nil {
			return nil, err
		}
		if err := d.Policy.Validate(); err != nil {
			return nil, err
		}
	}
	if m.usage != "" {
		d.Usage = insights.Usage{}
		if err := strictJSON(m.usage, &d.Usage); err != nil {
			return nil, err
		}
		if err := d.Usage.Validate(); err != nil {
			return nil, err
		}
	}
	if m.savings != "" {
		if demo {
			return nil, errors.New("a savings ledger requires real billing history")
		}
		if err := strictJSON(m.savings, &d.Ledger); err != nil {
			return nil, err
		}
		if err := insights.ValidateLedger(d.Ledger); err != nil {
			return nil, err
		}
	}
	if m.commitments != "" {
		var report commitments.Report
		if err := strictJSON(m.commitments, &report); err != nil {
			return nil, err
		}
		if err := report.Validate(time.Now()); err != nil {
			return nil, err
		}
		d.Commitments = &report
	}
	var mu sync.Mutex
	var files []string
	var cache = map[string]http.Handler{}
	// Snapshot files are immutable. Build a new set of scoped handlers when
	// the published names change. Never expose a partially loaded collection.
	get := func(login string) (http.Handler, error) {
		mu.Lock()
		defer mu.Unlock()
		if m.managed.HasInventory() {
			snaps := m.managed.History()
			n := len(snaps)
			if n != len(d.Snapshots) || n > 0 && !snaps[n-1].AsOf.Equal(d.Snapshots[n-1].AsOf) {
				d.Snapshots = snaps
				cache = map[string]http.Handler{}
			}
		}
		if m.directory != "" {
			paths, err := insights.ArchiveFiles(m.directory)
			if err != nil {
				return nil, err
			}
			if !slices.Equal(paths, files) {
				snaps, err := insights.ReadSnapshots(paths)
				if err != nil {
					return nil, err
				}
				files = paths
				d.Snapshots = snaps
				cache = map[string]http.Handler{}
			}
		}
		if cache[login] == nil {
			data := d
			data.Owner = viewers[login].Owner
			data.MonthlyBudget = viewers[login].MonthlyBudget
			cache[login] = dashboard.WithData(load, history, data)
		}
		return cache[login], nil
	}
	if m.directory != "" {
		if _, err := get(""); err != nil {
			return nil, err
		}
	}
	return dashboard.GuardHost(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		login := ""
		if len(viewers) > 0 {
			name, secret, ok := r.BasicAuth()
			v, found := viewers[name]
			if !ok || !found || subtle.ConstantTimeCompare([]byte(secret), []byte(v.password)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="FinOps", charset="UTF-8"`)
				http.Error(w, "Sign in required", http.StatusUnauthorized)
				return
			}
			login = name
		}
		h, err := get(login)
		if err != nil {
			http.Error(w, "Inventory unavailable", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	})), nil
}

func (m monitorOptions) database(addr string, st *store.Store, worker string, snapshot *fleet.Snapshot, demo bool) (http.Handler, error) {
	return m.handler(addr, reportLoader(st, worker), func(ctx context.Context, now time.Time, p allocation.Period) (allocation.History, error) {
		if st == nil {
			return allocation.DemoHistory(now, p), nil
		}
		return allocation.LoadHistory(ctx, st, worker, now, p)
	}, snapshot, demo)
}

func metricsCmd() *cobra.Command {
	var endpoint, cpu, mem, disk, out, choices string
	var days int
	c := &cobra.Command{Use: "metrics", Short: "Collect hourly utilization from a Prometheus range API", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		u, err := insights.Prometheus(cmd.Context(), endpoint, os.Getenv("FINOPS_PROMETHEUS_TOKEN"), map[string]string{"cpu": cpu, "memory": mem, "filesystem": disk}, time.Now(), days)
		if err != nil {
			return err
		}
		if choices != "" {
			if err := strictJSON(choices, &u.Alternatives); err != nil {
				return err
			}
			if err := u.Validate(); err != nil {
				return err
			}
		}
		if out == "" {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(u)
		}
		f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		return errors.Join(json.NewEncoder(f).Encode(u), f.Close())
	}}
	f := c.Flags()
	f.StringVar(&endpoint, "prometheus", "", "Prometheus base URL")
	f.StringVar(&cpu, "cpu-query", `finops_usage_percent{metric="cpu"}`, "hourly peak CPU percentage by resource_id")
	f.StringVar(&mem, "memory-query", `finops_usage_percent{metric="memory"}`, "hourly peak memory usage percentage by resource_id")
	f.StringVar(&disk, "filesystem-query", `finops_usage_percent{metric="filesystem"}`, "filesystem usage percent by resource_id")
	f.IntVar(&days, "days", 30, "days of observations, 7 to 30")
	f.StringVar(&out, "out", "", "new JSON file (default stdout)")
	f.StringVar(&choices, "alternatives", "", "approved smaller sizes and rates JSON array")
	return c
}
