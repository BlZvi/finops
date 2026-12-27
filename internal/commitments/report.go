// Package commitments describes observed coverage, independent of billing costs
// and recommendations. Units and eligibility rules can differ across lines.
package commitments

import (
	"fmt"
	"math"
	"strings"
	"time"
)

type Report struct {
	From    string `json:"from"`
	Through string `json:"through"`
	Demo    bool   `json:"demo"`
	Lines   []Line `json:"lines"`
}

type Line struct {
	Cloud    string   `json:"cloud"`
	Account  string   `json:"account"`
	Kind     string   `json:"kind"`
	Service  string   `json:"service"`
	Currency string   `json:"currency"`
	Unit     string   `json:"unit"`
	Covered  *float64 `json:"covered"`
	Eligible *float64 `json:"eligible"`
	Coverage *float64 `json:"coverage"` // Percentage. Null for missing data or no eligible usage.
}

// Measure computes a ratio of totals, never an average of percentages.
func (l *Line) Measure(covered, eligible float64) error {
	if covered < 0 || eligible < covered || !finite(covered) || !finite(eligible) {
		return fmt.Errorf("invalid covered or eligible amount")
	}
	l.Covered, l.Eligible, l.Coverage = &covered, &eligible, nil
	if eligible > 0 {
		pct := covered / eligible * 100
		l.Coverage = &pct
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (r Report) Validate(now time.Time) error {
	from, err := time.Parse(time.DateOnly, r.From)
	through, endErr := time.Parse(time.DateOnly, r.Through)
	if err != nil || endErr != nil || from.After(through) || !through.Before(now.UTC().Truncate(24*time.Hour)) {
		return fmt.Errorf("commitments require a completed UTC date range")
	}
	if r.Lines == nil {
		return fmt.Errorf("missing commitment lines")
	}
	seen := map[[5]string]bool{}
	for _, l := range r.Lines {
		k := [5]string{l.Cloud, l.Account, l.Kind, l.Service, l.Unit}
		if seen[k] {
			return fmt.Errorf("duplicate commitment line")
		}
		seen[k] = true
		for _, field := range k {
			if strings.TrimSpace(field) == "" {
				return fmt.Errorf("missing commitment scope or unit")
			}
		}
		if l.Unit == "hours" && l.Currency != "" || l.Unit != "hours" && (l.Unit != l.Currency || len(l.Currency) != 3) {
			return fmt.Errorf("inconsistent commitment unit and currency")
		}
		if l.Covered == nil && l.Eligible == nil && l.Coverage == nil {
			continue
		}
		pct := l.Coverage
		if l.Covered == nil || l.Eligible == nil || l.Measure(*l.Covered, *l.Eligible) != nil {
			return fmt.Errorf("invalid commitment amounts")
		}
		if (pct == nil) != (l.Coverage == nil) || pct != nil && (!finite(*pct) || math.Abs(*pct-*l.Coverage) > 0.00001) {
			return fmt.Errorf("inconsistent commitment coverage")
		}
	}
	return nil
}

func Demo(now time.Time) Report {
	today := now.UTC().Truncate(24 * time.Hour)
	r := Report{
		From: today.AddDate(0, 0, -30).Format(time.DateOnly), Through: today.AddDate(0, 0, -1).Format(time.DateOnly), Demo: true,
		Lines: []Line{
			{Cloud: "aws", Account: "424200000004", Kind: "Savings Plans", Service: "Eligible services", Unit: "USD", Currency: "USD"},
			{Cloud: "aws", Account: "424200000004", Kind: "Reservations", Service: "Amazon EC2", Unit: "hours"},
			{Cloud: "azure", Account: "platform-dev", Kind: "Savings Plans + reservations", Service: "Virtual Machines", Unit: "USD", Currency: "USD"},
			{Cloud: "aws", Account: "424200000007", Kind: "Reservations", Service: "Amazon EC2", Unit: "hours"},
		},
	}
	_ = r.Lines[0].Measure(1260, 1800)
	_ = r.Lines[1].Measure(612, 720)
	_ = r.Lines[2].Measure(0, 395)
	return r
}
