package allocation

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestHistoryPeriod(t *testing.T) {
	now := time.Date(2024, 3, 1, 7, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ span, through, previous, from, until string }{
		{"", "", "2024-01-01", "2024-01-31", "2024-03-01"},
		{"7d", "2024-02-08", "2024-01-26", "2024-02-02", "2024-02-09"},
		{"90d", "", "2023-09-03", "2023-12-02", "2024-03-01"},
		{"12mo", "", "2022-03-01", "2023-03-01", "2024-03-01"},
		{"12mo", "2024-02-28", "2022-02-01", "2023-02-01", "2024-02-01"},
	} {
		p, err := HistoryPeriod(now, tc.span, tc.through)
		if err != nil || p.Previous.Format(time.DateOnly) != tc.previous || p.From.Format(time.DateOnly) != tc.from || p.Until.Format(time.DateOnly) != tc.until || p.Monthly != (tc.span == "12mo") {
			t.Fatalf("period %+v: %+v %v", tc, p, err)
		}
	}
	for _, args := range [][]string{{"31d", ""}, {"7d", "2024-03-01"}, {"7d", "2024-03-03"}, {"30d", "2024-02-30"}} {
		if _, err := HistoryPeriod(now, args[0], args[1]); err == nil {
			t.Errorf("invalid window %v", args)
		}
	}
}

func TestDailyChargesCSV(t *testing.T) {
	now := time.Date(2024, 3, 1, 4, 0, 0, 0, time.UTC)
	p, _ := HistoryPeriod(now, "7d", "")
	charges, err := ReadBillingCSV(strings.NewReader("\ufeffday,cloud,account,currency,cost,service,owner,project,ttl\n" +
		"2024-02-29,GCP,prod,usd,10,Storage,alice,logs,30d\n" +
		"2024-02-29,gcp,prod,USD,-10,Storage,alice,logs,30d\n" +
		"2024-02-27,gcp,prod,USD,-1,Storage,alice,logs,30d\n" +
		"2024-02-01,gcp,prod,USD,300,Storage,alice,logs,30d\n" +
		"2024-02-17,gcp,prod,EUR,4,Storage,alice,logs,30d\n" +
		"2024-03-01,gcp,prod,USD,20,Storage,alice,logs,30d\n"))
	if err != nil {
		t.Fatal(err)
	}
	h := BuildHistory(p, charges)
	if len(h.Lines) != 2 || h.Lines[0].Currency != "EUR" || h.Lines[0].Daily["2024-02-17"] != 4 {
		t.Fatalf("separate currency/previous: %+v", h)
	}
	usd := h.Lines[1].Daily
	if v, ok := usd["2024-02-29"]; !ok || v != 0 || len(usd) != 2 || usd["2024-02-27"] != -1 {
		t.Fatalf("net charges: %+v", usd)
	}
	r := Build(now, charges)
	if len(r.Lines) != 1 || r.Lines[0].Actual != -1 || r.Lines[0].First != "2024-02-01" || r.Lines[0].DaysLeft != 1 {
		t.Fatalf("first day or credits: %+v", r)
	}
}

func TestRejectBadBillingCSV(t *testing.T) {
	for _, s := range []string{"", "day,cost\n", "day,cloud,account,currency,cost,cost\n",
		"day,cloud,account,currency,cost\n2024-01-01,gcp,p,USD,NaN",
		"day,cloud,account,currency,cost\n2024-13-01,gcp,p,USD,1",
		"day,cloud,account,currency,cost\n2024-01-01,gcp,p,,5",
		"day,cloud,account,currency,cost\n2024-01-01,gcp,p,USD"} {
		if _, err := ReadBillingCSV(strings.NewReader(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestDemoMatchesExpiry(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	p, _ := HistoryPeriod(now, "7d", "")
	h := DemoHistory(now, p)
	if !h.Demo || len(h.Lines) == 0 {
		t.Fatal("missing demo")
	}
	totals := map[string]float64{}
	for _, l := range h.Lines {
		for d, cost := range l.Daily {
			if d >= h.From {
				totals[l.Currency] += cost
			}
		}
	}
	for _, l := range Demo(now).Lines {
		totals[l.Currency] -= l.Actual
	}
	for k, v := range totals {
		if math.Abs(v) > 1e-6 {
			t.Errorf("different billed total for %s by %v", k, v)
		}
	}
}
