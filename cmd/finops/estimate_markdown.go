package main

import (
	"fmt"
	"html"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
)

func cell(s string) string {
	s = html.EscapeString(strings.Join(strings.Fields(s), " "))
	return strings.NewReplacer("|", "&#124;", "[", "&#91;", "]", "&#93;", "*", "&#42;", "\\", "&#92;", "`", "&#96;").Replace(s)
}

func attributed(v, from string) string {
	if v == "" {
		return "Missing"
	}
	if from == "project" {
		return cell(v) + " (project)"
	}
	return cell(v)
}

func estimateMarkdown(title string, p allocation.Projection, inventory bool, keys core.AllocationKeys, notes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\nSnapshot taken %s. Each range starts at this time.\n\n", cell(title), p.Start.Format(time.RFC3339))
	for _, note := range notes {
		fmt.Fprintf(&b, "- %s\n", note)
	}
	if len(p.Lines) == 0 {
		return b.String() + "\nNo resources or charge groups found.\n"
	}
	type totals struct {
		count, unpriced int
		gib             int64
		costs           []float64
	}
	table := func(title, header string, group func(allocation.Estimate) string) {
		data := map[string]*totals{}
		for _, l := range p.Lines {
			key := group(l) + " | " + cell(l.Currency)
			t := data[key]
			if t == nil {
				t = &totals{costs: make([]float64, len(p.Ranges))}
				data[key] = t
			}
			t.count++
			t.gib += l.GiB
			if l.Unpriced {
				t.unpriced++
			}
			for i, cost := range l.Costs {
				t.costs[i] += cost
			}
		}
		fmt.Fprintf(&b, "\n## %s\n\n| %s | Currency | Count |", title, header)
		if inventory {
			b.WriteString(" GiB | Unpriced |")
		}
		for _, h := range p.Ranges {
			fmt.Fprintf(&b, " %s |", h.Label)
		}
		b.WriteString("\n|" + strings.Repeat(" --- |", strings.Count(header, "|")+2))
		numbers := 1 + len(p.Ranges)
		if inventory {
			numbers += 2
		}
		b.WriteString(strings.Repeat(" ---: |", numbers) + "\n")
		for _, k := range slices.Sorted(maps.Keys(data)) {
			t := data[k]
			fmt.Fprintf(&b, "| %s | %d |", k, t.count)
			if inventory {
				fmt.Fprintf(&b, " %d | %d |", t.gib, t.unpriced)
			}
			for _, cost := range t.costs {
				if t.unpriced == t.count {
					b.WriteString(" N/A |")
				} else {
					fmt.Fprintf(&b, " %.2f |", cost)
				}
			}
			b.WriteByte('\n')
		}
	}
	table("Projected cost", "Scope", func(l allocation.Estimate) string { return "Total" })
	table("By state", "Type | State", func(l allocation.Estimate) string { return l.Kind + " | " + cell(l.State) })
	table("By owner", "Owner", func(l allocation.Estimate) string { return attributed(l.Owner, l.OwnerFrom) })
	table("By project label", "Project", func(l allocation.Estimate) string { return attributed(l.Project, l.ProjectFrom) })
	table("By expiry", "TTL status", func(l allocation.Estimate) string { return l.Status })
	if inventory {
		type coverage struct{ n, owner, project, ttl int }
		groups := map[string]*coverage{}
		for _, l := range p.Lines {
			scope := l.Kind + " " + l.State
			if groups[scope] == nil {
				groups[scope] = &coverage{}
			}
			g := groups[scope]
			g.n++
			if l.OwnerFrom == "resource" {
				g.owner++
			}
			if l.ProjectFrom == "resource" {
				g.project++
			}
			if l.TTLFrom == "resource" {
				g.ttl++
			}
		}
		fmt.Fprintf(&b, "\n## Direct resource labels\n\n| Scope | Count | %s | %s | %s |\n| --- | ---: | ---: | ---: | ---: |\n", cell(keys.Owner), cell(keys.Project), cell(keys.TTL))
		for _, k := range slices.Sorted(maps.Keys(groups)) {
			g := groups[k]
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", cell(k), g.n, g.owner, g.project, g.ttl)
		}
		table("By machine or disk type", "Type | State | Class", func(l allocation.Estimate) string { return l.Kind + " | " + cell(l.State) + " | " + cell(l.Class) })
	}
	table("Allocation details", "Cloud | Account | Type | State | Owner | Project | TTL", func(l allocation.Estimate) string {
		return strings.Join([]string{cell(l.Cloud), cell(l.Account), l.Kind, cell(l.State), attributed(l.Owner, l.OwnerFrom), attributed(l.Project, l.ProjectFrom), attributed(l.TTL, l.TTLFrom)}, " | ")
	})
	if inventory {
		b.WriteString("\n[Google VM prices](https://cloud.google.com/products/compute/pricing/general-purpose) and [disk prices](https://cloud.google.com/compute/disks-image-pricing)\n")
	}
	return b.String()
}
