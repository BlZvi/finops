package dashboard

import (
	"context"
	"encoding/json"
	"errors"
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
