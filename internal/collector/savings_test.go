package collector

import (
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestFindingsKeepGuessesOutOfTheSavings(t *testing.T) {
	fs := findings(&core.AuditReport{
		UnusedVolumes:    []core.UnusedResource{{ID: "vol", Region: "r", SizeGB: 100, MonthlyCost: 8, Tags: map[string]string{"Owner": "dana"}}},
		IdleNATGateways:  []core.NATGatewayInfo{{ID: "nat", Region: "r", PotentialSavings: 32.85}},
		StoppedInstances: []core.ComputeInstance{{ID: "vm", Region: "r", State: "stopped"}},
	})
	got := map[string]core.Finding{}
	for _, f := range fs {
		got[f.ResourceID] = f
	}
	if v := got["vol"]; v.Confidence != core.Likely || v.Owner != "dana" || *v.MonthlySaving != 8 {
		t.Errorf("%+v", v)
	}
	if n := got["nat"]; n.Confidence != core.Review || *n.MonthlySaving != 32.85 {
		t.Errorf("traffic was never checked: %+v", n)
	}
	if v := got["vm"]; v.Confidence != core.Review || v.MonthlySaving != nil {
		t.Errorf("stopped VM has no known saving: %+v", v)
	}
}

func TestOnlyCompletedChecksCanResolve(t *testing.T) {
	r := &core.AuditReport{Regions: []string{"us-east-1", "eu-west-1"}, Errors: []core.AuditError{
		{Check: core.CheckVolumes, Region: "eu-west-1", Message: "denied"}, {Check: core.CheckVMs, Message: "denied"}}}
	for _, tc := range []struct {
		kind, region string
		want         bool
	}{
		{core.CheckVolumes, "us-east-1", true},
		{core.CheckVolumes, "eu-west-1", false}, // failed there
		{core.CheckVMs, "us-east-1", false},     // failed everywhere
		{core.CheckIPs, "ap-south-1", false},    // not audited
	} {
		if got := checked(r)(tc.kind, tc.region); got != tc.want {
			t.Errorf("%s %s: %v", tc.kind, tc.region, got)
		}
	}
}

func TestUnpricedAndMigrationFindings(t *testing.T) {
	r := &core.AuditReport{UnusedIPs: []core.UnusedResource{{ID: "ip", Reason: "No IP configuration"}}, GP2Volumes: []core.GP2Volume{{ID: "v", MonthlySaving: new(2.25), Reason: "check peaks"}}}
	got := findings(r)
	if len(got) != 2 || got[0].MonthlySaving != nil || got[0].Confidence != core.Review || got[1].Confidence != core.Review || got[1].Kind != core.CheckGP2 || *got[1].MonthlySaving != 2.25 {
		t.Fatal(got)
	}
	r.Errors = []core.AuditError{{Check: core.CheckGP2, Region: "a"}}
	if checked(r)(core.CheckGP2, "a") || !checked(r)(core.CheckVolumes, "a") {
		t.Fatal("migration failure should only block migration resolutions")
	}
}
