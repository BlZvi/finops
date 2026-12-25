package allocation

import (
	"testing"
	"time"
)

func TestHorizon(t *testing.T) {
	now := time.Date(2024, 2, 29, 13, 0, 0, 0, time.UTC)
	periods, err := Horizons(now, []string{"3h", "2d", "1w", "1y", "4y"})
	if err != nil {
		t.Fatal(err)
	}
	for j, h := range []float64{3, 48, 168, 8760, 35064} {
		if periods[j].End.Sub(now).Hours() != h {
			t.Errorf("%s: %s", periods[j].Label, periods[j].End)
		}
	}
	for _, invalid := range []string{"7", "0h", "-1h", "2m", "0mo", "1201mo", "1.5mo", "1h1d", "10000000y", "1.5d", "2W", ""} {
		if _, err := Horizons(now, []string{invalid}); err == nil {
			t.Error(invalid)
		}
	}
	if _, err := Horizons(now, []string{"1y", "1y"}); err == nil {
		t.Error("duplicate")
	}
}

func TestCalendarMonths(t *testing.T) {
	for _, tc := range []struct{ start, period, want string }{
		{"2024-01-31", "1mo", "2024-02-29"},
		{"2025-01-31", "1mo", "2025-02-28"},
		{"2025-01-31", "2mo", "2025-03-31"},
		{"2026-03-31", "1mo", "2026-04-30"},
		{"2026-12-24", "1mo", "2027-01-24"},
	} {
		start, _ := time.Parse(time.DateOnly, tc.start)
		start = start.Add(13*time.Hour + 15*time.Minute)
		periods, err := Horizons(start, []string{tc.period})
		if err != nil {
			t.Fatal(err)
		}
		if got := periods[0].End.Format(time.RFC3339); got != tc.want+"T13:15:00Z" {
			t.Errorf("%s + %s = %s", tc.start, tc.period, got)
		}
	}

	// One resource runs through the range. The other's one-month TTL
	// expires on February 28, two days after the snapshot.
	now := time.Date(2025, 2, 26, 12, 0, 0, 0, time.UTC)
	periods, err := Horizons(now, []string{"1mo"})
	if err != nil {
		t.Fatal(err)
	}
	p := Project(now, periods, []Rate{
		{Group: Group{TTL: "infinite"}, Hourly: 1},
		{Group: Group{TTL: "1mo"}, Anchor: now.AddDate(0, 0, -26), Hourly: 1},
	})
	if p.Lines[0].Costs[0] != 28*24 || p.Lines[1].Costs[0] != 2*24 {
		t.Fatal(p.Lines)
	}
}

func TestRangeEstimates(t *testing.T) {
	now := time.Date(2026, 2, 10, 17, 15, 0, 0, time.UTC)
	periods, _ := Horizons(now, []string{"1h", "2d"})
	for _, tc := range []struct {
		ttl, status string
		short, long float64
	}{
		{"2h", "active", 1, 1}, {"3d", "active", 2, 96}, {"1h", "expired", 0, 0}, {"2026-02-11", "active", 2, 13.5},
		{"infinite", "infinite", 2, 96}, {"", "missing", 2, 96}, {"bad", "invalid", 2, 96},
	} {
		item := Rate{Group: Group{TTL: tc.ttl}, Anchor: now.Add(-90 * time.Minute), Hourly: 2}
		p := Project(now, periods, []Rate{item})
		row := p.Lines[0]
		if row.Status != tc.status || row.Costs[0] != tc.short || row.Costs[1] != tc.long {
			t.Errorf("%s %+v", tc.ttl, row)
		}
	}
}

func TestBillingProjection(t *testing.T) {
	now := time.Date(2026, 2, 10, 14, 0, 0, 0, time.UTC)
	periods, _ := Horizons(now, []string{"2d"})
	r := Report{Lines: []Line{
		{Group: Group{TTL: "4d", Currency: "EUR"}, First: "2026-02-07", Daily: 24},
		{Group: Group{Currency: "USD"}, First: "2026-02-07", Daily: 24, Status: "inactive"},
		{Group: Group{Currency: "USD", TTL: "infinite"}, First: "2026-02-07", Daily: 24, Last: "2026-02-09"},
	}}
	r.Lines[0].Last = "2026-02-09"
	r.Lines[1].Last = "2026-02-07"
	p := Project(now, periods, BillingRates(now, r))
	if len(p.Lines) != 3 || p.Lines[0].Costs[0] != 10 || p.Lines[1].Costs[0] != 0 || p.Lines[2].Costs[0] != 48 {
		t.Errorf("%+v", p.Lines)
	}
}
