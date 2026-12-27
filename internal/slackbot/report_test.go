package slackbot

import (
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

var now = time.Date(2026, 6, 11, 8, 0, 0, 0, time.UTC)

// costs has three workloads that each cost 10 USD a day.
func costs() allocation.Report {
	var cs []allocation.Charge
	for _, g := range []allocation.Group{
		{Cloud: "gcp", Account: "a", Currency: "USD", Owner: "ann", Project: "late", TTL: "2026-06-10"},
		{Cloud: "gcp", Account: "a", Currency: "USD", Owner: "bob", Project: "ends", TTL: "2026-06-15T08:00:00Z"},
		{Cloud: "gcp", Account: "a", Currency: "USD", Owner: "cat", Project: "open"},
	} {
		for i := 1; i <= 7; i++ {
			cs = append(cs, allocation.Charge{Group: g, Day: allocation.Midnight(now).AddDate(0, 0, -i), Cost: 10})
		}
	}
	return allocation.Build(now, cs)
}

func TestForecastStopsAtTTL(t *testing.T) {
	got := forecast(Data{Now: now, Costs: costs()}, "", 5)
	for _, want := range []string{
		// late: 0, ends: 4 days = 40, open: 70 and 300
		"USD: 110.00 in the next 7 days, 340.00 in the next 30 if everything stops at its TTL; 900.00 if nothing is removed",
		"late (ann): expired 2026-06-10, still 10.00 USD a day",
		"ends (bob): ends 2026-06-15",
		"open (cat): 10.00 USD a day",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if got := forecast(Data{Now: now, Costs: costs()}, "BOB", 5); !strings.Contains(got, "USD: 40.00 in the next 7 days, 40.00") || strings.Contains(got, "ann") {
		t.Errorf("filter: %s", got)
	}
}

func TestReportShowsOnlyWhatIsNew(t *testing.T) {
	d := Data{Now: now, Costs: costs(),
		Spend: []store.Spend{{Currency: "USD", Yesterday: 30, Week: 210, PreviousWeek: 140, Month: 300}},
		Anomalies: []store.StoredAnomaly{
			{Anomaly: core.Anomaly{Service: "fresh", Impact: 5}, Detected: now.Add(-time.Hour)},
			{Anomaly: core.Anomaly{Service: "old", Impact: 9}, Detected: now.Add(-48 * time.Hour)}},
		Savings: []store.Saving{{ID: 1, Finding: core.Finding{Name: "oldvol"}, FirstSeen: now.Add(-48 * time.Hour)}},
		Gaps:    []string{"aws-prod: error"}}
	got := Text(Report(d))
	for _, want := range []string{"210.00 in the last 7 days (+50%), 300.00 this month, heading for 900.00", "fresh", "aws-prod: error"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, no := range []string{"old in", "New savings", "Top movers"} {
		if strings.Contains(got, no) {
			t.Errorf("unexpected %q in\n%s", no, got)
		}
	}
	if got := Text(Answer(d, " anomalies")); !strings.Contains(got, "old in") {
		t.Errorf("the command lists the whole week: %s", got)
	}
	if got := Answer(d, "what?")[0].Title; got != "Commands" {
		t.Errorf("unknown command: %s", got)
	}
}

func TestFit(t *testing.T) {
	got := fit(strings.Repeat("• "+strings.Repeat("é", 97)+"\n", 60))
	if n := len([]rune(got)); n > 3000 || !strings.HasSuffix(got, "é\n…") {
		t.Fatalf("%d characters, ends %q", n, got[len(got)-10:])
	}
}
