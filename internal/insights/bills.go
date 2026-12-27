package insights

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Drivers are observed changes, grouped on the exact provider dimensions.
// A reported zero is distinct from a missing bill day.
type Driver struct {
	allocation.Dimensions
	Before     float64 `json:"before"`
	Now        float64 `json:"now"`
	Change     float64 `json:"change"`
	BeforeDays int     `json:"beforeDays"`
	Days       int     `json:"days"`
}
type Match struct {
	Cloud      string  `json:"cloud"`
	Account    string  `json:"account"`
	Days       int     `json:"days"`
	Billed     float64 `json:"billedUSD"`
	Estimated  float64 `json:"estimatedUSD"`
	Difference float64 `json:"differenceUSD"`
}
type Remediation struct {
	Name     string  `json:"name"`
	Day      string  `json:"day"`
	Cloud    string  `json:"cloud"`
	Account  string  `json:"account"`
	Owner    string  `json:"owner"`
	Project  string  `json:"project"`
	Currency string  `json:"currency"`
	Service  string  `json:"service"`
	Expected float64 `json:"expectedWeekly"`
}
type Outcome struct {
	Remediation
	Before   *float64 `json:"before"`
	After    *float64 `json:"after"`
	Observed *float64 `json:"observed"`
}

type Balance struct {
	From      string   `json:"from"`
	Limit     float64  `json:"limitUSD"`
	Recorded  float64  `json:"recordedUSD"`
	Days      int      `json:"recordedDays"`
	Expected  int      `json:"expectedDays"`
	Remaining *float64 `json:"remainingUSD"`
}

// The monthly budget is USD only. Missing days never grant extra headroom.
func MonthlyBalance(h allocation.History, first, until time.Time, limit float64) Balance {
	b := Balance{From: first.Format(time.DateOnly), Limit: limit, Expected: int(until.Sub(first).Hours() / 24)}
	end := until.Format(time.DateOnly)
	seen := map[string]bool{}
	for _, line := range h.Lines {
		if line.Currency != "USD" {
			continue
		}
		for date, n := range line.Daily {
			if date >= b.From && date < end {
				seen[date] = true
				b.Recorded += n
			}
		}
	}
	b.Days = len(seen)
	if b.Days == b.Expected && b.Days > 0 {
		b.Remaining = fleet.USD(limit - b.Recorded)
	}
	return b
}

func ValidateLedger(items []Remediation) error {
	seen := map[string]bool{}
	for _, x := range items {
		if _, err := time.Parse(time.DateOnly, x.Day); err != nil || x.Name == "" || seen[x.Name] || x.Cloud == "" || x.Account == "" || x.Service == "" || len(x.Currency) != 3 || x.Expected < 0 {
			return fmt.Errorf("invalid or duplicate savings record %q", x.Name)
		}
		seen[x.Name] = true
	}
	return nil
}

// Compare equal 7-day windows, excluding the day of the change.
// A fall in charges is evidence of a change, not proof of its cause.
func Outcomes(items []Remediation, h allocation.History) []Outcome {
	out := []Outcome{}
	for _, x := range items {
		d, _ := time.Parse(time.DateOnly, x.Day)
		values := map[string]float64{}
		for _, l := range h.Lines {
			if l.Cloud != x.Cloud || l.Account != x.Account || l.Service != x.Service || l.Currency != x.Currency || x.Owner != "" && l.Owner != x.Owner || x.Project != "" && l.Project != x.Project {
				continue
			}
			for day, n := range l.Daily {
				values[day] += n
			}
		}
		window := func(first int) *float64 {
			sum := 0.
			for i := first; i < first+7; i++ {
				v, ok := values[d.AddDate(0, 0, i).Format(time.DateOnly)]
				if !ok {
					return nil
				}
				sum += v
			}
			return fleet.USD(sum)
		}
		r := Outcome{Remediation: x, Before: window(-7), After: window(1)}
		if r.Before != nil && r.After != nil {
			r.Observed = fleet.USD(*r.Before - *r.After)
		}
		out = append(out, r)
	}
	return out
}

func Drivers(h allocation.History, p allocation.Period) []Driver {
	out := []Driver{}
	previous, from, until := p.Previous.Format(time.DateOnly), p.From.Format(time.DateOnly), p.Until.Format(time.DateOnly)
	for _, l := range h.Lines {
		d := Driver{Dimensions: l.Dimensions}
		for day, n := range l.Daily {
			if day < previous || day >= until {
				continue
			}
			if day < from {
				d.Before += n
				d.BeforeDays++
			} else {
				d.Now += n
				d.Days++
			}
		}
		if d.BeforeDays+d.Days == 0 {
			continue
		}
		d.Change = d.Now - d.Before
		out = append(out, d)
	}
	slices.SortStableFunc(out, func(a, b Driver) int {
		if a.Currency != b.Currency {
			return cmp.Compare(a.Currency, b.Currency)
		}
		return cmp.Compare(math.Abs(b.Change), math.Abs(a.Change))
	})
	return out
}

type account struct{ cloud, id string }
type estimate struct{ hours, cost float64 }
type dayKey struct {
	account
	date string
}

// Integrate the rate between successive observations with a 26-hour freshness
// cap. Only compare full, priced UTC days that have a matching USD bill.
func Reconcile(history []fleet.Snapshot, h allocation.History, p allocation.Period) []Match {
	out := []Match{}
	if len(history) == 0 || history[0].Demo != h.Demo {
		return out
	}
	totals := map[dayKey]estimate{}
	for i, s := range history {
		stop := s.AsOf.Add(26 * time.Hour)
		if i+1 < len(history) && history[i+1].AsOf.Before(stop) {
			stop = history[i+1].AsOf
		}
		if stop.After(p.Until) {
			stop = p.Until
		}
		start := s.AsOf.UTC()
		if start.Before(p.From) {
			start = p.From
		}
		if !stop.After(start) {
			continue
		}
		rates := map[account]float64{}
		unknown := map[account]bool{}
		for _, r := range s.Resources {
			k := account{r.Cloud, r.Account}
			if r.Hourly == nil {
				unknown[k] = true
			} else {
				rates[k] += *r.Hourly
			}
		}
		for start.Before(stop) {
			end := allocation.Midnight(start).Add(24 * time.Hour)
			if stop.Before(end) {
				end = stop
			}
			duration := end.Sub(start).Hours()
			for k, rate := range rates {
				if unknown[k] {
					continue
				}
				key := dayKey{k, start.Format(time.DateOnly)}
				x := totals[key]
				x.hours += duration
				x.cost += duration * rate
				totals[key] = x
			}
			start = end
		}
	}
	bills := map[dayKey]float64{}
	mixed := map[dayKey]bool{}
	for _, line := range h.Lines {
		for day, cost := range line.Daily {
			key := dayKey{account{line.Cloud, line.Account}, day}
			if line.Currency != "USD" {
				mixed[key] = true
			} else {
				bills[key] += cost
			}
		}
	}
	byAccount := map[account]Match{}
	for k, v := range bills {
		x := totals[k]
		if mixed[k] || math.Abs(x.hours-24) > .000001 {
			continue
		}
		a := byAccount[k.account]
		a.Cloud = k.cloud
		a.Account = k.id
		a.Days++
		a.Billed += v
		a.Estimated += x.cost
		a.Difference = a.Billed - a.Estimated
		byAccount[k.account] = a
	}
	for _, a := range byAccount {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Match) int { return cmp.Compare(a.Cloud+"/"+a.Account, b.Cloud+"/"+b.Account) })
	return out
}
