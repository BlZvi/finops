// Package allocation estimates remaining charges through the end of a tagged
// workload's life. A group, not an individual VM, is the unit of attribution.
package allocation

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const Window = 7

type Group struct {
	Cloud    string `json:"cloud"`
	Account  string `json:"account"`
	Currency string `json:"currency"`
	Owner    string `json:"owner"`
	Project  string `json:"project"`
	TTL      string `json:"ttl"`
}

type Charge struct {
	Group
	First, Day time.Time
	Cost       float64
	Service    string
}

type Line struct {
	Group
	Services    map[string]float64 `json:"services"`
	First       string             `json:"first"`
	Last        string             `json:"last"`
	Actual      float64            `json:"actual"`
	Daily       float64            `json:"daily"`
	Remaining   *float64           `json:"remaining"`
	AfterExpiry float64            `json:"afterExpiry"`
	Expiry      string             `json:"expiry,omitempty"`
	DaysLeft    float64            `json:"daysLeft"`
	Status      string             `json:"status"`
	Relative    bool               `json:"relative,omitempty"`
}

type Report struct {
	AsOf    string   `json:"asOf"`
	From    string   `json:"from"`
	Demo    bool     `json:"demo"`
	CSV     bool     `json:"csv,omitempty"`
	Lines   []Line   `json:"lines"`
	Sources []Source `json:"sources"`
}

type Source struct {
	Name    string     `json:"name"`
	Cloud   string     `json:"cloud"`
	Status  string     `json:"status"`
	Updated *time.Time `json:"updated"`
}

// Expiry is exclusive. Anchor a relative TTL to the first recorded charge in
// the group, never to the sync date or to the start of a rolling window.
func expiry(raw string, first time.Time) (time.Time, bool) {
	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		return t, false
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), false
	}
	// Numeric expiry labels use Unix seconds or milliseconds. Keep shorter
	// bare numbers invalid so a duration must still include its unit.
	if (len(raw) == 10 || len(raw) == 13) && raw[0] >= '1' && raw[0] <= '9' {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if len(raw) == 13 {
				return time.UnixMilli(n).UTC(), false
			}
			return time.Unix(n, 0).UTC(), false
		}
	}
	if first.IsZero() {
		return time.Time{}, false
	}
	if end, ok := advance(first, raw); ok {
		return end, true
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return first.Add(d), true
	}
	return time.Time{}, false
}

func Midnight(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour) }

// Build uses complete UTC days only. A credit reduces spend but never implies
// negative future usage. Missing and invalid TTLs have no estimate.
func Build(now time.Time, charges []Charge) Report {
	today := Midnight(now)
	from := today.AddDate(0, 0, -Window)
	report := Report{AsOf: today.Format(time.DateOnly), From: from.Format(time.DateOnly), Lines: []Line{}, Sources: []Source{}}
	type bucket struct {
		first, last time.Time
		costs       [Window]float64
		services    map[string]float64
	}
	groups := map[Group]*bucket{}
	for _, c := range charges {
		if c.Day.Before(from) || !c.Day.Before(today) {
			continue
		}
		b := groups[c.Group]
		if b == nil {
			b = &bucket{services: map[string]float64{}}
			groups[c.Group] = b
		}
		first := c.First
		if first.IsZero() || first.After(c.Day) {
			first = c.Day
		}
		if b.first.IsZero() || first.Before(b.first) {
			b.first = first
		}
		if c.Day.After(b.last) {
			b.last = c.Day
		}
		b.costs[int(c.Day.Sub(from)/(24*time.Hour))] += c.Cost
		service := c.Service
		if service == "" {
			service = "All services"
		}
		b.services[service] += c.Cost
	}
	for g, b := range groups {
		line := Line{Group: g, Services: b.services, First: b.first.Format(time.DateOnly), Last: b.last.Format(time.DateOnly)}
		end, relative := expiry(g.TTL, b.first)
		line.Relative = relative
		for i, v := range b.costs {
			line.Actual += v
			if !end.IsZero() && !from.AddDate(0, 0, i).Before(end) {
				line.AfterExpiry += v
			}
		}
		days := min(float64(Window), today.Sub(b.first).Hours()/24)
		line.Daily = math.Max(0, line.Actual/days)
		switch {
		case g.TTL == "":
			line.Status = "missing"
		case strings.EqualFold(g.TTL, "infinite"):
			line.Status = "infinite"
		case end.IsZero():
			line.Status = "invalid"
		default:
			line.Expiry = end.Format(time.RFC3339)
			line.DaysLeft = math.Max(0, end.Sub(today).Hours()/24)
			switch {
			case !end.After(today):
				line.Status = "expired"
			case b.last.Before(today.AddDate(0, 0, -2)):
				line.Status = "inactive"
			case line.DaysLeft <= 3:
				line.Status = "soon"
			default:
				line.Status = "active"
			}
			if line.Status != "inactive" {
				remaining := line.Daily * line.DaysLeft
				line.Remaining = &remaining
			}
		}
		report.Lines = append(report.Lines, line)
	}
	slices.SortFunc(report.Lines, func(a, b Line) int {
		if a.Actual > b.Actual {
			return -1
		}
		if a.Actual < b.Actual {
			return 1
		}
		return strings.Compare(fmt.Sprint(a.Group), fmt.Sprint(b.Group))
	})
	return report
}
