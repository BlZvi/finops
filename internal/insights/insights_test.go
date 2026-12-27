package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

var base = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func snapshot(at time.Time, hourly float64) fleet.Snapshot {
	return fleet.Snapshot{AsOf: at, Source: "test", Resources: []fleet.Resource{{ID: "db", Kind: "Database", Cloud: "aws", Account: "a", Hourly: fleet.USD(hourly), Created: base, State: "running", Class: "db.big", Tags: map[string]string{"owner": "amy", "project": "dev", "ttl": "6h", "team": "dev", "build-number": "82", "deployment_id": "nightly"}}}}
}

func TestArchiveAndChanges(t *testing.T) {
	examples, usage, ledger := Demo(base)
	if err := usage.Validate(); err != nil || len(examples) != 32 || ValidateLedger(ledger) != nil {
		t.Fatal("demo", err)
	}
	for _, s := range examples {
		if err := s.Prepare(nil); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".collect-temp.tmp"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	a, b := snapshot(base, 1), snapshot(base.Add(time.Hour), .5)
	b.Resources[0].Tags["owner"] = "sam"
	b.Resources = append(b.Resources, fleet.Resource{ID: "unpriced", Cloud: "gcp", Account: "b", Kind: "Disk"})
	for _, s := range []fleet.Snapshot{b, a} {
		if _, err := WriteSnapshot(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := WriteSnapshot(dir, a); err == nil {
		t.Error("replaced existing snapshot")
	}
	files, err := ArchiveFiles(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("files %v: %v", files, err)
	}
	snaps, err := ReadSnapshots(files)
	if err != nil || !snaps[0].AsOf.Equal(base) {
		t.Fatalf("snapshots %v: %v", snaps, err)
	}
	_, before, _ := snaps[0].Analyze("1d", 0, nil)
	_, after, _ := snaps[1].Analyze("1d", 0, nil)
	changes := Changes(before, after)
	if len(changes) != 2 || *changes[0].Difference != -12 || changes[0].PreviousOwner != "amy" || !slices.Contains(changes[0].Why, "Tags changed") || changes[1].Difference != nil {
		t.Fatalf("changes %+v", changes)
	}
	reverse := Changes(after, before)
	if !slices.Contains(reverse[1].Why, "No longer observed") {
		t.Error(reverse)
	}
	if _, err := ReadSnapshots([]string{files[0], files[0]}); err == nil {
		t.Error("duplicate timestamp accepted")
	}
	path, err := WriteSnapshot(dir, fleet.Demo(base.AddDate(0, 0, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSnapshots([]string{path, files[0]}); err == nil {
		t.Error("mixed demo history")
	}
}

func TestGovernance(t *testing.T) {
	s := snapshot(base, 1)
	extra := fleet.Resource{ID: "extra", Account: "a", Cloud: "aws", Kind: "Disk", Defaults: map[string]string{"owner": "amy"}}
	s.Resources = append(s.Resources, extra)
	_, rows, _ := s.Analyze("1d", 0, nil)
	p := Policy{Rule: Rule{MaxTTLHours: 8}}
	g := Summarize(base, rows, p)
	if len(g.Accounts) != 1 || g.Accounts[0].Passing != 1 || g.Accounts[0].Unpriced != 1 || len(g.Teams) != 2 || len(g.Issues) != 1 || !slices.Contains(g.Issues[0].Reasons, "Inherited owner") {
		t.Fatalf("%+v", g)
	}
	if len(g.Runs) != 1 || g.Runs[0].Stack != "nightly" || g.Runs[0].Run != "82" || g.Runs[0].PlannedUSD != 6 || g.Runs[0].RunUSD != 24 {
		t.Fatal(g.Runs)
	}
	p.Accounts = map[string]Rule{"a": {Required: []string{"owner"}, AllowInherited: true}}
	if err := p.Validate(); err != nil || len(Check(base, rows[1], p)) != 0 {
		t.Fatal(err)
	}
	p.Accounts["a"] = Rule{MaxTTLHours: 5}
	if !slices.Contains(Check(base, rows[0], p), "Lifetime exceeds 5h") {
		t.Error("TTL not enforced")
	}
	for _, r := range []Rule{{Required: []string{"invented"}}, {Required: []string{"owner", "owner"}}, {MaxTTLHours: -1}} {
		if (Policy{Rule: r}).Validate() == nil {
			t.Error(r)
		}
	}
}

func TestMatchedDaysAndSavings(t *testing.T) {
	dim := allocation.Dimensions{Cloud: "aws", Account: "a", Owner: "amy", Service: "RDS", Currency: "USD"}
	daily := map[string]float64{}
	for i := 0; i < 15; i++ {
		v := 20.
		if i > 7 {
			v = 15
		}
		daily[base.AddDate(0, 0, i).Format(time.DateOnly)] = v
	}
	h := allocation.History{Lines: []allocation.Series{{Dimensions: dim, Daily: daily}}}
	p := allocation.Period{Previous: base.AddDate(0, 0, -1), From: base, Until: base.AddDate(0, 0, 3)}
	snaps := []fleet.Snapshot{snapshot(base, 1), snapshot(base.Add(12*time.Hour), 2)}
	m := Reconcile(snaps, h, p)
	if len(m) != 1 || m[0].Days != 1 || m[0].Estimated != 36 || m[0].Difference != -16 {
		t.Fatalf("partial days or wrong integration %+v", m)
	}
	d := Drivers(h, p)
	if len(d) != 1 || d[0].Days != 3 || d[0].BeforeDays != 0 || d[0].Now != 60 {
		t.Fatal(d)
	}
	items := []Remediation{{Name: "resize", Day: "2026-12-08", Cloud: "aws", Account: "a", Currency: "USD", Service: "RDS", Owner: "amy"}}
	if ValidateLedger(items) != nil || ValidateLedger(append(items, items...)) == nil {
		t.Error("ledger validation")
	}
	if got := Outcomes(items, h); len(got) != 1 || *got[0].Observed != 35 {
		t.Fatal(got)
	}
	if b := MonthlyBalance(h, base, p.Until, 50); *b.Remaining != -10 {
		t.Fatal(b)
	}
	delete(daily, "2026-12-02")
	if Outcomes(items, h)[0].Observed != nil || MonthlyBalance(h, base, p.Until, 50).Remaining != nil {
		t.Error("treated missing charge as zero")
	}
	daily["2026-12-02"] = 0
	if *Outcomes(items, h)[0].Observed != 15 {
		t.Error("dropped recorded zero")
	}
	h.Demo = true
	if len(Reconcile(snaps, h, p)) != 0 {
		t.Error("compared demo to real")
	}
	h.Demo = false
	dim.Currency = "EUR"
	h.Lines = append(h.Lines, allocation.Series{Dimensions: dim, Daily: daily})
	if len(Reconcile(snaps, h, p)) != 0 {
		t.Error("mixed currency")
	}
	h.Lines = h.Lines[:1]
	snaps[1].Resources[0].Hourly = nil
	if len(Reconcile(snaps, h, p)) != 0 {
		t.Error("partial pricing")
	}
}

func TestUsageSafety(t *testing.T) {
	s := snapshot(base, 1)
	s.Resources = append(s.Resources, fleet.Resource{ID: "disk", Kind: "Disk"})
	_, rows, _ := s.Analyze("1d", 0, nil)
	end := base.AddDate(0, 0, 7)
	u := Usage{Alternatives: []Alternative{{ID: "db", From: "db.big", Class: "db.small", Hourly: fleet.USD(.5), CPU: .5, Memory: .5}}}
	for h := 0; h < 7*24; h++ {
		tm := base.Add(time.Duration(h) * time.Hour)
		u.Samples = append(u.Samples, Sample{"db", tm, "cpu", fleet.USD(10)}, Sample{"db", tm, "memory", fleet.USD(20)}, Sample{"disk", tm, "filesystem", fleet.USD(70 + float64(h/24))})
	}
	if err := u.Validate(); err != nil {
		t.Fatal(err)
	}
	got := u.Analyze(rows, end, 7)
	if got[0].Target != "db.small" || *got[0].Saving != 12 || got[1].Finding != "Capacity risk" || *got[1].Growth != 1 || *got[1].DaysLeft != 24 {
		t.Fatal(got)
	}
	u.Samples = append(u.Samples, Sample{"db", base, "cpu", fleet.USD(91)})
	got = u.Analyze(rows, end, 7)
	if got[0].Saving != nil || *got[0].CPU != 10 || got[0].Hours != 168 {
		t.Fatalf("peak bypassed %+v", got[0])
	}
	u.Samples = u.Samples[:3*163]
	if got := u.Analyze(rows, end, 7); got[0].Finding != "Insufficient samples" || got[1].Growth != nil {
		t.Error("stale data")
	}
	u.Samples = u.Samples[0:0]
	for i := 0; i < 168; i++ {
		u.Samples = append(u.Samples, Sample{"db", base.Add(time.Hour * time.Duration(i)), "cpu", fleet.USD(0)})
	}
	if got := u.Analyze(rows, end, 7); got[0].Hours != 0 || got[0].Saving != nil {
		t.Fatal(got)
	}
	var bad Usage
	if json.Unmarshal([]byte(`{"samples":[{"id":"db","at":"2026-01-01T00:00:00Z","metric":"cpu"}]}`), &bad) != nil || bad.Validate() == nil {
		t.Error("missing value inferred as zero")
	}
}

func TestPrometheus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/prom/api/v1/query_range" || r.Header.Get("Authorization") != "Bearer test" || r.FormValue("step") != "3600" {
			t.Error("wrong request")
		}
		if r.FormValue("query") == "bad" {
			http.Error(w, "backend key", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"resource_id":"db"},"values":[[%d,"11.5"]]}]}}`, base.Unix())
	}))
	defer srv.Close()
	queries := map[string]string{"cpu": "test"}
	u, err := Prometheus(context.Background(), srv.URL+"/prom", "test", queries, base.AddDate(0, 0, 7), 7)
	if err != nil || len(u.Samples) != 1 || *u.Samples[0].Value != 11.5 || u.Samples[0].ID != "db" {
		t.Fatal(u, err)
	}
	queries["cpu"] = "bad"
	for _, url := range []string{srv.URL + "/prom", "http://metrics.example", "https://secret@example.invalid"} {
		if _, err := Prometheus(context.Background(), url, "test", queries, base, 7); err == nil {
			t.Error("accepted invalid response or URL")
		}
	}
}
