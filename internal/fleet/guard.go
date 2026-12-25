package fleet

import (
	"errors"
	"fmt"
	"maps"
	"time"
)

// AuthorizeStop is intentionally separate from the dashboard. Callers must
// obtain current from the provider with the executing identity, never from
// a request body. An old snapshot alone cannot authorize a stop.
func AuthorizeStop(now time.Time, reviewed Snapshot, approvedID string, current []Resource) (Resource, error) {
	if reviewed.Demo || approvedID == "" || reviewed.AsOf.After(now) || now.Sub(reviewed.AsOf) > 15*time.Minute {
		return Resource{}, errors.New("use a real inventory collected within the past 15 minutes")
	}
	_, before, err := reviewed.Analyze("1h", 0, map[string]string{"id": approvedID})
	if err != nil || len(before) != 1 || len(before[0].Blocked) > 0 {
		return Resource{}, errors.New("snapshot policy blocks stop")
	}
	live := Snapshot{AsOf: now, Source: "provider verification", Resources: current}
	if err := live.Prepare(nil); err != nil {
		return Resource{}, err
	}
	_, after, err := live.Analyze("1h", 0, map[string]string{"id": approvedID})
	if err != nil || len(after) != 1 || len(after[0].Blocked) > 0 {
		return Resource{}, errors.New("current policy blocks stop")
	}
	a, b := before[0], after[0]
	if a.Name != b.Name || a.Class != b.Class || a.Account != b.Account || a.Cloud != b.Cloud || a.Location != b.Location || a.Expires != b.Expires || !a.Created.Equal(b.Created) || !maps.Equal(a.Tags, b.Tags) || !maps.Equal(a.Sources, b.Sources) {
		return Resource{}, fmt.Errorf("resource identity or tags changed since review")
	}
	for _, r := range live.Resources {
		if r.ID == approvedID {
			return r, nil
		}
	}
	return Resource{}, errors.New("no matching VM")
}
