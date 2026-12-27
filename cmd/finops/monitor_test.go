package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
)

func readMonitor(t *testing.T, h http.Handler, path, body, login, secret string, code int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if login != "" {
		r.SetBasicAuth(login, secret)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: %d, want %d. %.180s", path, w.Code, code, w.Body.String())
	}
	return w.Body.String()
}

func TestViewerScope(t *testing.T) {
	file := filepath.Join(t.TempDir(), "viewers.json")
	if err := os.WriteFile(file, []byte(`{"alex":{"owner":"Alex Chen","passwordEnv":"TEST_VIEWER_SECRET","monthlyBudgetUSD":900},"maya":{"owner":"Maya Patel","passwordEnv":"TEST_MAYA_SECRET"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	m := monitorOptions{viewers: file}
	const addr = "127.0.0.1:8080"
	const secret = "viewer-test-credential"
	t.Setenv("TEST_MAYA_SECRET", "another-test-value")
	t.Setenv("TEST_VIEWER_SECRET", "")
	if _, err := m.database(addr, nil, "", nil, true); err == nil {
		t.Fatal("missing credential")
	}
	t.Setenv("TEST_VIEWER_SECRET", secret)
	if _, err := m.database(":8080", nil, "", nil, true); err == nil {
		t.Fatal("non-loopback enabled")
	}
	h, err := m.database(addr, nil, "", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	readMonitor(t, h, "/", "", "", "", 401)
	readMonitor(t, h, "/api/v1/resources", "", "alex", "wrong", 401)
	for _, path := range []string{"/api/allocations", "/api/history", "/api/v1/resources", "/api/v1/allocations", "/api/v1/insights", "/api/v1/history", "/api/v1/kubernetes", "/api/v1/resources?owner=Maya%20Patel", "/api/v1/insights?account=424200000007"} {
		b := readMonitor(t, h, path, "", "alex", secret, 200)
		for _, key := range []string{"Maya Patel", "worker-aws", "build-agent", "424200000007", "Savings Plans", secret} {
			if strings.Contains(b, key) {
				t.Fatalf("owner leak %s in %s", key, path)
			}
		}
		if path == "/api/v1/insights" && (!strings.Contains(b, `"limitUSD":900`) || !strings.Contains(b, "build-aws") || !strings.Contains(b, `"commitments":null`)) {
			t.Fatal("missing budget or scoped inventory")
		}
	}
	other := "aws/424200000004/worker-aws"
	readMonitor(t, h, "/api/v1/resources/"+url.PathEscape(other), "", "alex", secret, 404)
	readMonitor(t, h, "/api/v1/actions/preview", `{"id":"`+other+`","action":"stop"}`, "alex", secret, 404)
	readMonitor(t, h, "/api/v1/resources/"+url.PathEscape(other), "", "maya", "another-test-value", 200)
	for _, q := range []string{"usageDays=6", "window=12mo", "window=1w", "compare=31", "owner=alex", "account=a&account=b", "range=100y"} {
		readMonitor(t, h, "/api/v1/insights?"+q, "", "alex", secret, 400)
	}
}

func TestMonitorReload(t *testing.T) {
	dir := t.TempDir()
	if _, err := reminderInventory(dir); err == nil {
		t.Fatal("empty directory accepted for reminders")
	}
	cmd := inventoryCmd()
	cmd.SetArgs([]string{"--demo", "--history-dir", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	m := monitorOptions{directory: dir}
	h, err := m.handler("127.0.0.1:8090", reportLoader(nil, ""), func(context.Context, time.Time, allocation.Period) (allocation.History, error) {
		return allocation.History{}, errors.New("private database details")
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(expected int) {
		b := readMonitor(t, h, "/api/v1/insights", "", "", "", 200)
		var resp struct {
			BillingError bool
			Observations []insights.Observation
		}
		if err := json.Unmarshal([]byte(b), &resp); err != nil || !resp.BillingError || len(resp.Observations) != expected || strings.Contains(b, "private database") {
			t.Fatal(resp, err)
		}
	}
	check(1)
	if _, err := insights.WriteSnapshot(dir, fleet.Demo(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	check(2)
	latest, err := reminderInventory(dir)
	if err != nil || !latest.AsOf.After(time.Now()) {
		t.Fatal("reminder did not select the new file", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshot-invalid.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	readMonitor(t, h, "/api/v1/insights", "", "", "", 503)
}

func TestMonitorFlagsAndInvalidInputs(t *testing.T) {
	auto := inventoryCmd()
	auto.SetArgs([]string{"--demo", "--catalog-prices"})
	auto.SilenceUsage = true
	if err := auto.Execute(); err == nil || !strings.Contains(err.Error(), "catalog-prices") {
		t.Error("demo must remain offline", err)
	}
	seen := map[string]bool{}
	for _, cmd := range platformCommands() {
		seen[cmd.Name()] = true
	}
	for _, name := range []string{"ci", "metrics", "prices", "commitments", "slack", "inventory"} {
		if !seen[name] {
			t.Error(name)
		}
	}
	for _, args := range [][]string{{"--demo", "--interval", "1h"}, {"--demo", "--history-dir", "unused", "--interval", "1s"}, {"--demo", "--history-dir", "unused", "--out", "unused"}} {
		c := inventoryCmd()
		c.SetArgs(args)
		c.SilenceUsage = true
		if err := c.Execute(); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	file := filepath.Join(t.TempDir(), "policy.json")
	for _, data := range []string{`{"maxTTLHours":-1}`, `{"required":["misspelled"]}`, `{"reqired":["owner"]}`, `{} {}`} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := (monitorOptions{policy: file}).database("", nil, "", nil, true); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}
