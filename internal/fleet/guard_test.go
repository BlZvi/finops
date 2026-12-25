package fleet

import (
	"testing"
	"time"
)

func TestAuthorizeStopRequiresFreshUnchangedIdentity(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	review := Demo(now)
	review.Demo = false
	id := review.Resources[0].ID
	if err := review.Prepare(nil); err != nil {
		t.Fatal(err)
	}
	if r, err := AuthorizeStop(now, review, id, Demo(now).Resources); err != nil || r.ID != id {
		t.Fatalf("%+v %v", r, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Resource)
	}{
		{"new owner", func(r *Resource) { r.Tags["Owner"] = "someone else" }},
		{"new id", func(r *Resource) { r.ID += "-new" }},
		{"managed", func(r *Resource) { r.Managed = true }},
		{"cluster", func(r *Resource) { r.Cluster = "production" }},
		{"protected", func(r *Resource) { r.Tags["protected"] = "true" }},
		{"protected parent", func(r *Resource) { r.Defaults["protected"] = "true" }},
		{"prod parent", func(r *Resource) { r.Defaults["stage"] = "prod" }},
		{"unopted", func(r *Resource) { delete(r.Tags, "on_expiry") }},
		{"stopped", func(r *Resource) { r.State = "stopped" }},
		{"different kind", func(r *Resource) { r.Kind = "Disk" }},
		{"different instance", func(r *Resource) { r.Created = r.Created.Add(-time.Minute) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := Demo(now).Resources
			tc.change(&live[0])
			if _, err := AuthorizeStop(now, review, id, live); err == nil {
				t.Fatal("unsafe stop authorized")
			}
		})
	}
	for _, at := range []time.Time{now.Add(16 * time.Minute), now.Add(-time.Second)} {
		if _, err := AuthorizeStop(at, review, id, Demo(now).Resources); err == nil {
			t.Fatal("accepted stale or future inventory")
		}
	}
	if _, err := AuthorizeStop(now, Demo(now), id, Demo(now).Resources); err == nil {
		t.Fatal("accepted demo inventory")
	}
}
func TestUnassignedPodCannotPassOwnerFilter(t *testing.T) {
	s := Demo(time.Now())
	s.Pods[0].CPU = nil
	s.Pods[0].Memory = nil
	s.Pods[0].NodeID = ""
	if n := len(s.Kubernetes(nil, map[string]string{"owner": "bob"}).Pods); n != 0 {
		t.Fatalf("%d pods with no matching owner", n)
	}
	if n := len(s.Kubernetes(nil, map[string]string{"cloud": "aws"}).Pods); n != 1 {
		t.Fatalf("%d AWS pods", n)
	}
}
func TestReviewDrafts(t *testing.T) {
	s := Demo(time.Now())
	_, rows, _ := s.Analyze("1d", 0, map[string]string{"id": s.Resources[0].ID})
	r := rows[0]
	plan, err := Preview(s.AsOf, r, "extend", "24h")
	if err != nil || !plan.PreviewOnly || len(plan.Blocked) > 0 || plan.ProposedExpiry != s.AsOf.Add(24*time.Hour).Format(time.RFC3339) {
		t.Fatalf("%+v %v", plan, err)
	}
	r.Sources["owner"] = "inherited:owner"
	for _, action := range []string{"notify", "extend"} {
		p, err := Preview(s.AsOf, r, action, "1d")
		if err != nil || len(p.Blocked) == 0 {
			t.Fatalf("accepted inherited owner for %s", action)
		}
	}
}
