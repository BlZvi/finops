package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
)

func TestCSVHistoryAPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daily.csv")
	err := os.WriteFile(path, []byte("day,cloud,account,currency,cost,owner,project,service\n"+
		"2024-01-12,gcp,example,USD,12.25,ops,dev,Storage\n"+
		"2024-01-12,gcp,example,USD,-1,ops,dev,Storage\n"), 0600)
	if err != nil {
		t.Fatal(err)
	}
	h, err := csvDashboard(path)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/history?range=7d&through=2024-01-16", nil))
	var r allocation.History
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK || len(r.Lines) != 1 || !r.CSV || r.Demo || r.From != "2024-01-10" || r.Through != "2024-01-16" || r.Lines[0].Daily["2024-01-12"] != 11.25 {
		t.Fatalf("unexpected CSV report %v %d %+v", err, w.Code, r)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/history?through="+time.Now().UTC().Format(time.DateOnly), nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("accepted partial day: %d", w.Code)
	}
}

func TestDigestPreview(t *testing.T) {
	var out bytes.Buffer
	cmd := digestCmd()
	cmd.SetArgs([]string{"--demo"})
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Maya Patel · USD") || !strings.Contains(out.String(), "Maya Patel · EUR") {
		t.Fatal(out.String())
	}
	cmd.SetArgs([]string{"--demo", "--send-to", "slack"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("demo must not send")
	}
}
