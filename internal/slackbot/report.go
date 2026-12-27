// Package slackbot writes the daily cost report and answers questions about it over Socket Mode.
package slackbot

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Data is everything a report can show.
type Data struct {
	Now       time.Time
	Spend     []store.Spend
	Costs     allocation.Report // charges by owner, project and TTL
	Anomalies []store.StoredAnomaly
	Movers    []store.Mover
	Budgets   []store.BudgetBurn
	Savings   []store.Saving
	Gaps      []string // sources whose data is missing or old
}

// Load reads the stored data. It makes no cloud calls.
func Load(ctx context.Context, st *store.Store, now time.Time) (Data, error) {
	d := Data{Now: now.UTC()}
	today := allocation.Midnight(now)
	var err error
	if d.Spend, err = st.Spends(ctx, today); err != nil {
		return d, err
	}
	if d.Costs, err = allocation.Load(ctx, st, "", now); err != nil {
		return d, err
	}
	if d.Anomalies, err = st.RecentAnomalies(ctx, today.AddDate(0, 0, -7)); err != nil {
		return d, err
	}
	if d.Movers, err = st.Movers(ctx, today, 25); err != nil {
		return d, err
	}
	if d.Budgets, err = st.BudgetsAtRisk(ctx); err != nil {
		return d, err
	}
	if d.Savings, err = st.ListSavings(ctx, false); err != nil {
		return d, err
	}
	for _, s := range d.Costs.Sources {
		if s.Status != "ok" {
			d.Gaps = append(d.Gaps, s.Name+": "+s.Status)
		}
	}
	stale, err := st.StaleConnections(ctx, now.Add(-36*time.Hour), nil)
	for _, c := range stale {
		if !slices.ContainsFunc(d.Gaps, func(g string) bool { return strings.HasPrefix(g, c.Name+": ") }) {
			d.Gaps = append(d.Gaps, c.Name+": no good sync in 36 hours")
		}
	}
	return d, err
}

// Section is one part of a report. Title is fixed text. Body holds cloud tag values, which are
// untrusted, so it must be shown as plain text.
type Section struct{ Title, Body string }

// Report is the daily summary. Short lists; the bot commands show more.
func Report(d Data) []Section {
	day := d.Now.Add(-24 * time.Hour)
	fresh := slices.DeleteFunc(slices.Clone(d.Anomalies), func(a store.StoredAnomaly) bool { return a.Detected.Before(day) })
	saved := slices.DeleteFunc(slices.Clone(d.Savings), func(s store.Saving) bool { return s.FirstSeen.Before(day) })
	out := []Section{{"Spend", spend(d)}, {"Forecast by TTL", forecast(d, "", 5)}, {"New anomalies", anomalies(fresh, 5)}}
	if len(d.Movers) > 0 {
		out = append(out, Section{"Top movers", movers(d.Movers, 5)})
	}
	if len(d.Budgets) > 0 {
		out = append(out, Section{"Budgets running out", budgets(d.Budgets, 5)})
	}
	if len(saved) > 0 {
		out = append(out, Section{"New savings", savings(saved, 5)})
	}
	if len(d.Gaps) > 0 {
		out = append(out, Section{"Incomplete data", list(d.Gaps, 5, clean)})
	}
	return out
}

const help = `report: the daily report, now
ttl [owner or project]: forecast until expiry, optionally for one owner or project
anomalies: cost spikes of the last 7 days
movers: largest changes, last 7 days against the 7 before
budgets: budgets that are used up or will be this month
savings: open savings findings`

// Answer runs one command, such as "ttl alice".
func Answer(d Data, text string) []Section {
	command, filter, _ := strings.Cut(strings.TrimSpace(text), " ")
	switch strings.ToLower(command) {
	case "report":
		return Report(d)
	case "ttl", "forecast":
		return []Section{{"Forecast by TTL", forecast(d, strings.TrimSpace(filter), 25)}}
	case "anomalies":
		return []Section{{"Anomalies, last 7 days", anomalies(d.Anomalies, 25)}}
	case "movers":
		return []Section{{"Top movers", movers(d.Movers, 25)}}
	case "budgets":
		return []Section{{"Budgets running out", budgets(d.Budgets, 25)}}
	case "savings":
		return []Section{{"Open savings", savings(d.Savings, 25)}}
	}
	return []Section{{"Commands", help}}
}

func spend(d Data) string {
	if len(d.Spend) == 0 {
		return "No costs collected in this period."
	}
	today := allocation.Midnight(d.Now)
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	done, days := today.Sub(month).Hours()/24, month.AddDate(0, 1, 0).Sub(month).Hours()/24
	return list(d.Spend, 10, func(s store.Spend) string {
		line := fmt.Sprintf("%s: %.2f yesterday (may still rise), %.2f in the last 7 days%s", s.Currency, s.Yesterday, s.Week, change(s.Week, s.PreviousWeek))
		if done > 0 {
			line += fmt.Sprintf(", %.2f this month, heading for %.2f", s.Month, s.Month/done*days)
		}
		return line
	})
}

func change(now, before float64) string {
	if before <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%+.0f%%)", (now-before)/before*100)
}

// forecast projects the billing rate of the last 7 days forward and stops each workload at its TTL.
func forecast(d Data, filter string, limit int) string {
	if len(d.Costs.Lines) == 0 {
		return "No costs with a TTL. Set billing_mode = \"allocation\" on a connection to collect owner, project and TTL."
	}
	periods, _ := allocation.Horizons(d.Now, []string{"7d", "30d"}) // constant labels
	type item struct {
		allocation.Line
		daily float64
	}
	type total struct{ week, month, uncapped, overdue, open float64 }
	totals := map[string]*total{}
	var overdue, ending, open []item
	matched := false
	filter = strings.ToLower(filter)
	for i, e := range allocation.Project(d.Now, periods, allocation.BillingRates(d.Now, d.Costs)).Lines {
		l := item{d.Costs.Lines[i], e.Hourly * 24}
		if !strings.Contains(strings.ToLower(l.Owner), filter) && !strings.Contains(strings.ToLower(l.Project), filter) {
			continue
		}
		matched = true
		t := totals[l.Currency]
		if t == nil {
			t = &total{}
			totals[l.Currency] = t
		}
		t.week += e.Costs[0]
		t.month += e.Costs[1]
		t.uncapped += l.daily * 30
		if l.daily == 0 {
			continue
		}
		switch e.Status {
		case "expired":
			// A recent average can consist entirely of pre-expiry charges.
			if l.AfterExpiry > 0 {
				t.overdue += l.daily
				overdue = append(overdue, l)
			}
		case "active":
			ending = append(ending, l)
		case "missing", "invalid":
			t.open += l.daily
			open = append(open, l)
		}
	}
	if !matched {
		return "No owner or project matches."
	}
	var b strings.Builder
	currencies := make([]string, 0, len(totals))
	for c := range totals {
		currencies = append(currencies, c)
	}
	slices.Sort(currencies)
	for _, c := range currencies {
		t := totals[c]
		fmt.Fprintf(&b, "%s: %.2f in the next 7 days, %.2f in the next 30 if everything stops at its TTL", c, t.week, t.month)
		if t.uncapped-t.month >= 0.01 {
			fmt.Fprintf(&b, "; %.2f if nothing is removed", t.uncapped)
		}
		b.WriteString("\n")
	}
	costly := func(a, b item) int { return cmp.Compare(b.daily, a.daily) }
	group := func(title string, items []item, order func(a, b item) int, line func(item) string) {
		if len(items) > 0 {
			slices.SortStableFunc(items, order)
			fmt.Fprintf(&b, "\n%s:\n%s\n", title, list(items, limit, line))
		}
	}
	group("Expired but still billing", overdue, costly, func(l item) string {
		return fmt.Sprintf("%s: expired %s, still %.2f %s a day", name(l.Line), l.Expiry[:10], l.daily, l.Currency)
	})
	group("Expiring next", ending, func(a, b item) int { return cmp.Compare(a.DaysLeft, b.DaysLeft) }, func(l item) string {
		left := l.daily * math.Max(0, l.DaysLeft)
		return fmt.Sprintf("%s: ends %s, %.2f %s a day, about %.2f to go", name(l.Line), l.Expiry[:10], l.daily, l.Currency, left)
	})
	group("No valid TTL, so no end date", open, costly, func(l item) string {
		return fmt.Sprintf("%s: %.2f %s a day", name(l.Line), l.daily, l.Currency)
	})
	return strings.TrimSpace(b.String())
}

func name(l allocation.Line) string {
	return cmp.Or(clean(l.Project), "no project") + " (" + cmp.Or(clean(l.Owner), "no owner") + ")"
}

func anomalies(as []store.StoredAnomaly, limit int) string {
	if len(as) == 0 {
		return "None."
	}
	return list(as, limit, func(a store.StoredAnomaly) string {
		when := ""
		if !a.StartDay.IsZero() {
			when = " on " + a.StartDay.Format(time.DateOnly)
		}
		return fmt.Sprintf("%s in %s %s: %.2f above normal%s", clean(a.Service), a.Cloud, clean(a.AccountID), a.Impact, when)
	})
}

func movers(ms []store.Mover, limit int) string {
	if len(ms) == 0 {
		return "No changes."
	}
	return list(ms, limit, func(m store.Mover) string {
		return fmt.Sprintf("%s in %s %s: %+.2f %s%s", clean(m.Name), m.Cloud, clean(m.AccountID), m.Week-m.PreviousWeek, m.Currency, change(m.Week, m.PreviousWeek))
	})
}

func budgets(bs []store.BudgetBurn, limit int) string {
	if len(bs) == 0 {
		return "None."
	}
	return list(bs, limit, func(b store.BudgetBurn) string {
		when := "used up"
		if b.OutOn != nil {
			when = "runs out " + b.OutOn.Format(time.DateOnly)
		}
		return fmt.Sprintf("%s in %s %s: %.2f of %.2f %s, %s", clean(b.Name), b.Cloud, clean(b.AccountID), b.Actual, b.Limit, b.Currency, when)
	})
}

func savings(ss []store.Saving, limit int) string {
	if len(ss) == 0 {
		return "None."
	}
	return list(ss, limit, func(s store.Saving) string {
		line := fmt.Sprintf("#%d %s in %s %s: %s", s.ID, clean(cmp.Or(s.Name, s.ResourceID)), s.Cloud, clean(s.AccountID), clean(s.Detail))
		if s.MonthlySaving != nil {
			line += fmt.Sprintf(", up to %.2f USD a month", *s.MonthlySaving)
		}
		return line + " (" + s.Confidence + ")"
	})
}

func list[T any](items []T, limit int, line func(T) string) string {
	var lines []string
	for i, v := range items {
		if i == limit {
			lines = append(lines, fmt.Sprintf("and %d more", len(items)-limit))
			break
		}
		lines = append(lines, "• "+line(v))
	}
	return strings.Join(lines, "\n")
}

// clean keeps a tag value on one line of reasonable length.
func clean(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return string(r)
}

// Text renders sections for a terminal.
func Text(sections []Section) string {
	var b strings.Builder
	for _, s := range sections {
		fmt.Fprintf(&b, "%s\n%s\n\n", s.Title, s.Body)
	}
	return strings.TrimSpace(b.String())
}
