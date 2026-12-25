package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
)

func TestDashboard(t *testing.T) {
	calls := 0
	h := Handler(func(context.Context) (allocation.Report, error) {
		calls++
		if calls == 1 {
			return allocation.Demo(time.Now()), nil
		}
		return allocation.Report{}, errors.New("private connection detail")
	}, func(context.Context, time.Time, allocation.Period) (allocation.History, error) {
		return allocation.History{}, errors.New("private connection detail")
	})
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/", 200}, {"GET", "/app.css", 200}, {"GET", "/icon.svg", 200}, {"GET", "/app.js", 200},
		{"GET", "/config.json", 404}, {"POST", "/api/allocations", 405},
		{"GET", "/api/allocations", 200}, {"GET", "/api/allocations", 503},
		{"GET", "/history.js", 200}, {"GET", "/api/history", 503}, {"GET", "/api/history?range=1000y", 400}, {"POST", "/api/history", 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(test.method, test.path, nil))
		if w.Code != test.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") == "" || strings.Contains(w.Body.String(), "private connection") {
			t.Fatal(test, w.Code)
		}
		if test.path == "/api/allocations" && test.status == http.StatusOK {
			var r allocation.Report
			if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || !r.Demo || len(r.Lines) < 3 {
				t.Fatal(r, err)
			}
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

// A website can point its own name at 127.0.0.1 (DNS rebinding) and read a dashboard without
// authentication through the visitor's browser. Only the Host header gives it away.
func TestLoopbackRejectsForeignHosts(t *testing.T) {
	h := Handler(func(context.Context) (allocation.Report, error) { return allocation.Demo(time.Now()), nil }, nil)
	for _, test := range []struct {
		local, host string
		status      int
	}{
		{"127.0.0.1", "127.0.0.1:8080", 200}, {"127.0.0.1", "localhost:8080", 200}, {"127.0.0.1", "LOCALHOST", 200},
		{"::1", "[::1]:8080", 200}, {"::1", "[::1]", 200},
		{"127.0.0.1", "evil.example:8080", 421}, {"127.0.0.1", "localhost.evil.example", 421}, {"::1", "evil.example", 421}, {"127.0.0.1", "", 421},
		{"10.0.0.5", "finops-abc.a.run.app", 200},
	} {
		r := httptest.NewRequest("GET", "/api/allocations", nil)
		r.Host = test.host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(test.local), Port: 8080}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Errorf("connection to %s with Host %q: status %d, want %d", test.local, test.host, w.Code, test.status)
		}
	}
}
