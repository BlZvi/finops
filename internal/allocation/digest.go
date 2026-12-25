package allocation

import (
	"fmt"
	"slices"
	"strings"
)

// Digest renders the same per-owner numbers for terminal preview and Slack.
// Cap the section length, and don't let tag text inject markup or mentions.
func Digest(r Report) string {
	type totals struct {
		actual, remaining, overrun float64
		unknown, soon              int
	}
	type key struct{ currency, owner string }
	byOwner := map[key]totals{}
	var keys []key
	for _, l := range r.Lines {
		k := key{l.Currency, l.Owner}
		v, ok := byOwner[k]
		if !ok {
			keys = append(keys, k)
		}
		v.actual += l.Actual
		v.overrun += l.AfterExpiry
		if l.Remaining != nil {
			v.remaining += *l.Remaining
		} else {
			v.unknown++
		}
		if l.Status == "soon" {
			v.soon++
		}
		byOwner[k] = v
	}
	slices.SortFunc(keys, func(a, b key) int {
		if a.currency != b.currency {
			return strings.Compare(a.currency, b.currency)
		}
		return strings.Compare(a.owner, b.owner)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "As of %s UTC · Last 7 days and estimated remaining cost\n", r.AsOf)
	for _, s := range r.Sources {
		if s.Status != "ok" {
			b.WriteString("Some sources are incomplete. Check sync status.\n")
			break
		}
	}
	if len(keys) == 0 {
		b.WriteString("No allocations in this period.")
	}
	for i, k := range keys {
		owner := strings.Join(strings.Fields(k.owner), " ")
		if owner == "" {
			owner = "Unassigned"
		}
		v := byOwner[k]
		line := fmt.Sprintf("\n%s · %s %.2f billed · %.2f remaining · %.2f after expiry · %d expiring soon · %d without estimate", owner, k.currency, v.actual, v.remaining, v.overrun, v.soon, v.unknown)
		if b.Len()+len(line) > 2850 {
			fmt.Fprintf(&b, "\n%d more owner groups in the dashboard.", len(keys)-i)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}
