package allocation

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Calendar months and years keep the UTC time and clamp the day to the
// last day of the target month when the original day doesn't exist.
func addMonths(start time.Time, months int) time.Time {
	end := start.AddDate(0, months, 0)
	if end.Day() != start.Day() {
		// AddDate normalized the overflow into the following month.
		return end.AddDate(0, 0, -end.Day())
	}
	return end
}

func advance(start time.Time, label string) (time.Time, bool) {
	if len(label) < 2 || label[0] < '1' || label[0] > '9' {
		return time.Time{}, false
	}
	unit := label[len(label)-1:]
	if strings.HasSuffix(label, "mo") {
		unit = "mo"
	}
	n, err := strconv.Atoi(strings.TrimSuffix(label, unit))
	if err != nil || n < 1 {
		return time.Time{}, false
	}
	start = start.UTC()
	switch unit {
	case "h":
		if n <= 24*36500 {
			return start.Add(time.Duration(n) * time.Hour), true
		}
	case "d":
		if n <= 36500 {
			return start.AddDate(0, 0, n), true
		}
	case "w":
		if n <= 36500/7 {
			return start.AddDate(0, 0, 7*n), true
		}
	case "mo":
		if n <= 1200 {
			return addMonths(start, n), true
		}
	case "y":
		if n <= 100 {
			return addMonths(start, 12*n), true
		}
	}
	return time.Time{}, false
}

type Horizon struct {
	Label string    `json:"label"`
	End   time.Time `json:"end"`
}

func Horizons(start time.Time, labels []string) ([]Horizon, error) {
	if len(labels) == 0 {
		return nil, fmt.Errorf("at least one range is required")
	}
	var result []Horizon
	seen := map[string]bool{}
	for _, label := range labels {
		end, ok := advance(start, label)
		if !ok {
			return nil, fmt.Errorf("invalid range %q: use a positive whole number of hours, days, weeks, months or years (e.g. 6h,3d,2w,1mo,1y)", label)
		}
		if seen[label] {
			return nil, fmt.Errorf("duplicate range %q", label)
		}
		seen[label] = true
		result = append(result, Horizon{label, end})
	}
	return result, nil
}

// Rate describes a single charge stream. Inventory uses resource creation as
// the clock for relative TTLs. Billing history uses first recorded usage.
type Rate struct {
	Group
	Anchor      time.Time `json:"-"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"`
	Class       string    `json:"class,omitempty"`
	GiB         int64     `json:"gib,omitempty"`
	OwnerFrom   string    `json:"ownerFrom"`
	ProjectFrom string    `json:"projectFrom"`
	TTLFrom     string    `json:"ttlFrom"`
	Hourly      float64   `json:"hourly"`
	Unpriced    bool      `json:"unpriced,omitempty"`
}

type Estimate struct {
	Rate
	Status  string    `json:"status"`
	Expires string    `json:"expires,omitempty"`
	Costs   []float64 `json:"costs"`
}

type Projection struct {
	Start  time.Time  `json:"start"`
	Ranges []Horizon  `json:"ranges"`
	Lines  []Estimate `json:"lines"`
}

// Project estimates forward spend, never historical actuals. An unknown TTL
// contributes the full period as a visible continuation assumption. An
// unpriced resource has null costs, distinguishable from zero-cost compute.
func Project(now time.Time, periods []Horizon, rates []Rate) Projection {
	p := Projection{Start: now.UTC(), Ranges: periods, Lines: make([]Estimate, 0, len(rates))}
	for _, r := range rates {
		line := Estimate{Rate: r}
		end, _ := expiry(r.TTL, r.Anchor)
		switch {
		case r.TTL == "":
			line.Status = "missing"
		case strings.EqualFold(r.TTL, "infinite"):
			line.Status = "infinite"
		case end.IsZero():
			line.Status = "invalid"
		default:
			line.Expires = end.Format(time.RFC3339Nano)
			line.Status = "active"
			if !now.Before(end) {
				line.Status = "expired"
			}
		}
		if !r.Unpriced {
			line.Costs = make([]float64, len(periods))
			for i, period := range periods {
				until := period.End
				if !end.IsZero() && until.After(end) {
					until = end
				}
				line.Costs[i] = r.Hourly * max(0, until.Sub(now).Hours())
			}
		}
		p.Lines = append(p.Lines, line)
	}
	return p
}

func BillingRates(now time.Time, report Report) []Rate {
	rates := make([]Rate, 0, len(report.Lines))
	for _, line := range report.Lines {
		first, _ := time.Parse(time.DateOnly, line.First)
		last, _ := time.Parse(time.DateOnly, line.Last)
		r := Rate{Group: line.Group, Kind: "Billing", State: "Recent", Hourly: line.Daily / 24, Anchor: first,
			OwnerFrom: "billing", ProjectFrom: "billing", TTLFrom: "billing"}
		if last.Before(Midnight(now).AddDate(0, 0, -2)) {
			r.State = "Inactive"
			r.Hourly = 0
		}
		rates = append(rates, r)
	}
	return rates
}
