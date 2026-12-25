package allocation

import (
	"math"
	"testing"
	"time"
)

func TestCostToExpiry(t *testing.T) {
	today := time.Date(2026, 2, 27, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ttl, status string
		left, after float64
	}{
		{"2026-03-05", "active", 60, 0},
		{"2026-02-28T14:00:00+02:00", "soon", 15, 0},
		{"1772280000", "soon", 15, 0},
		{"1772280000000", "soon", 15, 0},
		{"1771891200", "expired", 0, 30},
		{"2026-02-27", "expired", 0, 0},
		{"2026-02-24", "expired", 0, 30},
		{"10d", "soon", 20, 0},
		{"1w", "expired", 0, 10},
		{"2w", "active", 60, 0},
		{"1y", "active", 3570, 0},
		{"infinite", "infinite", -1, 0},
		{"INFINITE", "infinite", -1, 0},
		{"0w", "invalid", -1, 0},
		{"-1y", "invalid", -1, 0},
		{"192h", "expired", 0, 0},
		{"24h", "expired", 0, 70},
		{"", "missing", -1, 0},
		{"-2d", "invalid", -1, 0},
		{"86400", "invalid", -1, 0},
		{"17722800000", "invalid", -1, 0},
		{"0000000000", "invalid", -1, 0},
		{"+772280000", "invalid", -1, 0},
		{"2026-02-30", "invalid", -1, 0},
	} {
		t.Run(tc.ttl, func(t *testing.T) {
			var charges []Charge
			for d := 0; d <= 8; d++ {
				charges = append(charges, Charge{Group: Group{Owner: "ash", TTL: tc.ttl}, First: today.AddDate(0, 0, -8), Day: today.AddDate(0, 0, -d), Cost: 10})
			}
			r := Build(today.Add(19*time.Hour), charges)
			line := r.Lines[0]
			if line.Status != tc.status || line.Actual != 70 || line.AfterExpiry != tc.after || line.Daily != 10 {
				t.Fatalf("%+v", line)
			}
			if (line.Remaining == nil) != (tc.left < 0) || (line.Remaining != nil && math.Abs(*line.Remaining-tc.left) > 0.001) {
				t.Fatalf("remaining %+v", line.Remaining)
			}
		})
	}
}

func TestUnixExpiryIsAbsolute(t *testing.T) {
	got, relative := expiry("1772280000123", time.Time{})
	if relative || got.Location() != time.UTC || got.Format(time.RFC3339Nano) != "2026-02-28T12:00:00.123Z" {
		t.Fatalf("expiry = %v, relative = %t", got, relative)
	}
}

func TestSeparateGroupsAndCredits(t *testing.T) {
	now := Midnight(time.Now())
	charge := Charge{Group: Group{Cloud: "aws", Currency: "USD", Owner: "ops", Project: "edge", TTL: "5d"}, Day: now.AddDate(0, 0, -1), Cost: 40}
	charges := []Charge{charge, charge, charge, charge, charge}
	charges[1].Currency = "EUR"
	charges[2].Owner = ""
	charges[3].Cost = -60
	charges[4].Day = now.AddDate(0, 0, -4)
	charges[4].Project = "old"
	lines := Build(now, charges).Lines
	if len(lines) != 4 {
		t.Fatalf("%+v", lines)
	}
	for _, l := range lines {
		switch {
		case l.Project == "old":
			if l.Status != "inactive" || l.Remaining != nil {
				t.Fatal(l)
			}
		case l.Currency == "USD" && l.Owner == "ops":
			if l.Actual != -20 || l.Daily != 0 || *l.Remaining != 0 {
				t.Fatal(l)
			}
		default:
			if l.Actual != 40 || *l.Remaining != 160 {
				t.Fatal(l)
			}
		}
	}
}
