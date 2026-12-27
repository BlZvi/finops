// Package ci estimates Terraform changes and tagged runs using local data only.
package ci

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/insights"
)

type Options struct {
	Account, Location string
	RunID, Pipeline   string
	Range             string
	Policy            insights.Policy
	Rates             []fleet.SKU
	MaxUSD            *float64
}

type Item struct {
	ID      string   `json:"id"`
	Run     *float64 `json:"runUSD"`
	Planned *float64 `json:"plannedUSD"`
	Issues  []string `json:"issues,omitempty"`
}

type Estimate struct {
	KnownRun     float64  `json:"knownRunUSD"`
	KnownPlanned float64  `json:"knownPlannedUSD"`
	Unpriced     int      `json:"unpriced"`
	Unsupported  []string `json:"unsupported"`
	Items        []Item   `json:"items"`
}

func (e Estimate) complete() bool {
	return e.Unpriced == 0 && len(e.Unsupported) == 0
}

type Report struct {
	Source           string    `json:"source"`
	Pipeline         string    `json:"pipeline,omitempty"`
	RunID            string    `json:"runId,omitempty"`
	AsOf             time.Time `json:"asOf"`
	End              time.Time `json:"end"`
	Before           *Estimate `json:"before,omitempty"`
	After            Estimate  `json:"after"`
	Change           *float64  `json:"changeUSD"`
	PlannedChange    *float64  `json:"plannedChangeUSD"`
	MaxUSD           *float64  `json:"maxUSD,omitempty"`
	BudgetStatus     string    `json:"budgetStatus"`
	PolicyViolations int       `json:"policyViolations"`
	Passed           bool      `json:"passed"`
}

type input struct {
	fleet.Snapshot
	unsupported []string
	components  map[string]bool
}

// Keep nine decimal places so equivalent dollar amounts compare equally
// at a budget boundary despite binary floating-point rounding.
func dollars(n float64) float64 {
	if math.Abs(n) > math.MaxFloat64/1e9 {
		return n
	}
	return math.Round(n*1e9) / 1e9
}

func (o Options) estimate(in input, filters map[string]string, check bool) (Estimate, time.Time, int, error) {
	var e Estimate
	if err := in.Prepare(o.Rates); err != nil {
		return e, time.Time{}, 0, err
	}
	f, rows, err := in.Analyze(o.Range, 0, filters)
	if err != nil {
		return e, time.Time{}, 0, err
	}
	if math.IsInf(f.Run, 0) || math.IsInf(f.Planned, 0) || math.IsNaN(f.Run) || math.IsNaN(f.Planned) {
		return e, time.Time{}, 0, fmt.Errorf("estimated cost exceeds numeric range")
	}
	e = Estimate{KnownRun: dollars(f.Run), KnownPlanned: dollars(f.Planned), Unpriced: f.Unpriced, Unsupported: in.unsupported, Items: make([]Item, 0, len(rows))}
	var violations int
	for _, row := range rows {
		i := Item{ID: row.ID, Run: row.Run, Planned: row.Planned}
		// An inline disk belongs to the declared VM. Evaluate its policy once.
		if i.Run != nil {
			i.Run = fleet.USD(dollars(*i.Run))
			i.Planned = fleet.USD(dollars(*i.Planned))
		}
		if check && !in.components[row.ID] {
			i.Issues = insights.Check(f.AsOf, row, o.Policy)
			if len(i.Issues) > 0 {
				violations++
			}
		}
		e.Items = append(e.Items, i)
	}
	return e, f.End, violations, nil
}

func (o Options) report(before *input, after input, filters map[string]string) (Report, error) {
	r := Report{Source: after.Source, AsOf: after.AsOf, MaxUSD: o.MaxUSD, BudgetStatus: "disabled", Pipeline: o.Pipeline, RunID: o.RunID}
	if err := o.Policy.Validate(); err != nil {
		return r, err
	}
	if o.MaxUSD != nil && (*o.MaxUSD < 0 || math.IsNaN(*o.MaxUSD) || math.IsInf(*o.MaxUSD, 0)) {
		return r, fmt.Errorf("--max-usd must be a finite, nonnegative number")
	}
	for _, rate := range o.Rates {
		if strings.TrimSpace(rate.Class) == "" || strings.TrimSpace(rate.Location) == "" {
			return r, fmt.Errorf("rate requires an exact class and location")
		}
	}
	var err error
	r.After, r.End, r.PolicyViolations, err = o.estimate(after, filters, true)
	if err != nil {
		return r, err
	}
	if len(r.After.Items) == 0 && filters != nil {
		return r, fmt.Errorf("no inventory resources match both pipeline and run ID")
	}
	if o.MaxUSD != nil {
		switch {
		case !r.After.complete():
			r.BudgetStatus = "incomplete"
		case r.After.KnownRun > *o.MaxUSD:
			r.BudgetStatus = "exceeded"
		default:
			r.BudgetStatus = "within"
		}
	}
	r.Passed = r.After.complete() && r.PolicyViolations == 0 && r.BudgetStatus != "exceeded"
	if before != nil {
		pre, _, _, err := o.estimate(*before, nil, false)
		if err != nil {
			return r, err
		}
		r.Before = &pre
		if pre.complete() && r.After.complete() {
			r.Change = fleet.USD(dollars(r.After.KnownRun - pre.KnownRun))
			r.PlannedChange = fleet.USD(dollars(r.After.KnownPlanned - pre.KnownPlanned))
		} else {
			r.Passed = false
		}
	}
	return r, nil
}

// Run filters by both resolved labels, including the standard Jenkins aliases.
func (o Options) Run(snapshot fleet.Snapshot) (Report, error) {
	if strings.TrimSpace(o.Pipeline) == "" || strings.TrimSpace(o.RunID) == "" {
		return Report{}, fmt.Errorf("inventory requires --pipeline and --run-id")
	}
	if strings.TrimSpace(snapshot.Source) == "" {
		return Report{}, fmt.Errorf("inventory needs a source")
	}
	snapshot.Source = "Inventory run"
	if snapshot.Demo {
		snapshot.Source = "Demo inventory run"
	}
	return o.report(nil, input{Snapshot: snapshot, unsupported: []string{}}, map[string]string{"pipeline": o.Pipeline, "run_id": o.RunID})
}
