package fleet

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
)

type Plan struct {
	ID             string    `json:"id"`
	AsOf           time.Time `json:"asOf"`
	Action         string    `json:"action"`
	Operation      string    `json:"operation"`
	PreviewOnly    bool      `json:"previewOnly"`
	Blocked        []string  `json:"blocked"`
	Daily          *float64  `json:"dailyUSD"`
	ProposedExpiry string    `json:"proposedExpiry,omitempty"`
	Message        string    `json:"slackDraft"`
}

func Preview(asOf time.Time, r Row, action, duration string) (Plan, error) {
	p := Plan{ID: r.ID, AsOf: asOf, Action: action, PreviewOnly: true, Blocked: []string{}}
	if r.Hourly != nil {
		p.Daily = USD(*r.Hourly * 24)
	}
	note := "TTL " + r.Status
	if r.Expires != "" {
		note = "Expiry " + r.Expires
	}
	switch action {
	case "stop":
		p.Operation = "Stop VM and retain disks"
		if r.Cloud == "azure" {
			p.Operation = "Deallocate VM and retain disks"
		}
		p.Blocked = r.Blocked
	case "extend":
		start := asOf
		if t, err := time.Parse(time.RFC3339Nano, r.Expires); err == nil && t.After(start) {
			start = t
		}
		end, err := allocation.Horizons(start, []string{duration})
		if err != nil || end[0].End.After(start.AddDate(1, 0, 0)) {
			return Plan{}, fmt.Errorf("choose an extension up to one year")
		}
		p.ProposedExpiry = end[0].End.UTC().Format(time.RFC3339)
		p.Operation = "Propose expires_at " + p.ProposedExpiry
		if len(r.Conflicts) > 0 || !strings.HasPrefix(r.Sources["owner"], "resource:") || r.Status == "infinite" {
			p.Blocked = append(p.Blocked, "Resolve owner and expiry policy first")
		}
	case "notify":
		p.Operation = "Notify owner"
		if !strings.HasPrefix(r.Sources["owner"], "resource:") || slices.Contains(r.Conflicts, "owner") {
			p.Blocked = append(p.Blocked, "Verify the resource owner before sending")
		}
	default:
		return Plan{}, fmt.Errorf("choose stop, notify or extend")
	}
	clean := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(strings.Join(strings.Fields(s), " "))
	}
	p.Message = fmt.Sprintf("%s · %s / %s · %s · Owner %s · %s", clean(r.Name), clean(r.Cloud), clean(r.Account), clean(note), clean(r.Tags["owner"]), p.Operation)
	if p.Daily != nil {
		p.Message += fmt.Sprintf(" · USD %.2f/day at current rate", *p.Daily)
	}
	return p, nil
}
