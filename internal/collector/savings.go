package collector

import (
	"context"
	"fmt"
	"slices"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// backlogChecks are the audit checks whose findings enter the savings backlog. ECS services with
// missing tasks are an outage rather than a saving, and tags are covered by the ownership views.
var backlogChecks = []string{core.CheckVMs, core.CheckVolumes, core.CheckGP2, core.CheckIPs, core.CheckNAT, core.CheckSnapshots, core.CheckDatabases}

// syncSavings audits one account and updates its backlog. The audit makes free, read-only calls.
func syncSavings(ctx context.Context, st *store.Store, spec connect.Spec, a core.Account, prov core.CloudProvider) error {
	if spec.Params["savings_audit"] == "off" {
		return nil
	}
	r, err := prov.RunAudit(ctx, a.ID, core.AuditOptions{Regions: spec.Regions, CheckStopped: true, CheckUnused: true})
	if err != nil {
		return err
	}
	if err := st.SaveFindings(ctx, string(a.Cloud), a.ID, findings(r), checked(r)); err != nil {
		return err
	}
	var failed int
	var first core.AuditError
	for _, e := range r.Errors {
		if slices.Contains(backlogChecks, e.Check) {
			if failed == 0 {
				first = e
			}
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d check(s) incomplete, first %s %s: %s", failed, first.Check, first.Region, first.Message)
	}
	return nil
}

// checked reports whether the audit completed a check in a region. Only then does a missing
// finding mean that the resource is gone.
func checked(r *core.AuditReport) func(kind, region string) bool {
	return func(kind, region string) bool {
		if len(r.Regions) > 0 && !slices.Contains(r.Regions, region) {
			return false
		}
		return !slices.ContainsFunc(r.Errors, func(e core.AuditError) bool {
			return e.Check == kind && (e.Region == "" || e.Region == region)
		})
	}
}

// findings converts an audit report. Only unused resources that bill for nothing are "likely"
// savings; whatever may still be needed is "review" and stays out of the headline total.
func findings(r *core.AuditReport) []core.Finding {
	var out []core.Finding
	add := func(kind, region, id, name string, tags map[string]string, saving *float64, confidence, detail string) {
		out = append(out, core.Finding{Kind: kind, Region: region, ResourceID: id, Name: name, MonthlySaving: saving,
			Owner: fleet.Resolve(fleet.Resource{Tags: tags}).Tags["owner"], Confidence: confidence, Detail: detail})
	}
	unused := func(kind string, v core.UnusedResource, detail string) {
		var saving *float64
		confidence := core.Review
		if v.MonthlyCost > 0 {
			saving = &v.MonthlyCost
			confidence = core.Likely
		}
		if v.Reason != "" {
			detail = v.Reason + ". " + detail
		}
		add(kind, v.Region, v.ID, v.Name, v.Tags, saving, confidence, detail)
	}
	for _, v := range r.UnusedVolumes {
		unused(core.CheckVolumes, v, fmt.Sprintf("Unattached %d GiB disk. Confirm retention and backups with its owner before removal", v.SizeGB))
	}
	for _, v := range r.UnusedIPs {
		unused(core.CheckIPs, v, "Check DNS, allowlists and failover plans before releasing this public IP")
	}
	for _, v := range r.GP2Volumes {
		add(core.CheckGP2, v.Region, v.ID, v.Name, v.Tags, v.MonthlySaving, core.Review, v.Reason)
	}
	for _, n := range r.IdleNATGateways {
		add(core.CheckNAT, n.Region, n.ID, n.Tags["Name"], n.Tags, &n.PotentialSavings, core.Review, "NAT gateway; check its traffic, this audit does not")
	}
	for _, s := range r.OldSnapshots {
		add(core.CheckSnapshots, s.Region, s.ID, s.Tags["Name"], s.Tags, &s.Cost, core.Review,
			fmt.Sprintf("Snapshot of a %d GB volume, %d days old; the saving is an upper bound", s.VolumeSize, s.Age))
	}
	for _, d := range r.IdleRDSInstances {
		add(core.CheckDatabases, d.Region, d.ID, d.ID, d.Tags, &d.MonthlyCost, core.Review,
			fmt.Sprintf("Stopped %s database: storage still bills, and AWS restarts it after 7 days", d.InstanceClass))
	}
	for _, v := range r.StoppedInstances {
		add(core.CheckVMs, v.Region, v.ID, v.Name, v.Tags, nil, core.Review, fmt.Sprintf("VM %s (%s); its disks still bill", v.State, v.Type))
	}
	return out
}
