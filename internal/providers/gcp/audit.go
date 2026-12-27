package gcp

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	computev1 "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

func incompleteList(w *computepb.Warning, unreachable []string) bool {
	return len(unreachable) > 0 || w != nil && w.GetCode() != "NO_RESULTS_ON_PAGE"
}

func (p *Provider) auditDisks(ctx context.Context, report *core.AuditReport) error {
	c, err := computev1.NewDisksRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	it := c.AggregatedList(ctx, &computepb.AggregatedListDisksRequest{Project: report.AccountID})
	for {
		pair, err := it.Next()
		if err != nil && err != iterator.Done {
			return err
		}
		page, _ := it.Response.(*computepb.DiskAggregatedList)
		if incompleteList(page.GetWarning(), page.GetUnreachables()) || incompleteList(pair.Value.GetWarning(), nil) {
			return fmt.Errorf("incomplete GCP disk list")
		}
		if err == iterator.Done {
			return nil
		}
		for _, d := range pair.Value.GetDisks() {
			if d.GetStatus() == "" {
				return fmt.Errorf("missing GCP disk status")
			}
			if d.GetStatus() != "READY" || len(d.GetUsers()) != 0 {
				continue
			}
			region := extractZone(pair.Key)
			if region == "" || d.GetId() == 0 || d.GetSizeGb() <= 0 {
				return fmt.Errorf("missing GCP disk identity, scope or capacity")
			}
			kind := extractMachineType(d.GetType())
			v := core.UnusedResource{ID: fmt.Sprint(d.GetId()), Region: region, Type: kind, Name: d.GetName(), Tags: d.GetLabels(), SizeGB: int(d.GetSizeGb()),
				Reason: kind + " is READY with no users"}
			if strings.HasPrefix(region, "us-central1-") && extractZone(d.GetZone()) == region {
				if hourly, ok := iowaDisk(d); ok {
					v.MonthlyCost = hourly * 730
					v.Reason += ". Iowa list rate " + PriceDate + " over 730 hours"
				}
			}
			report.UnusedVolumes = append(report.UnusedVolumes, v)
		}
	}
}

func (p *Provider) auditIPs(ctx context.Context, report *core.AuditReport) error {
	c, err := computev1.NewAddressesRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	it := c.AggregatedList(ctx, &computepb.AggregatedListAddressesRequest{Project: report.AccountID})
	for {
		pair, err := it.Next()
		if err != nil && err != iterator.Done {
			return err
		}
		page, _ := it.Response.(*computepb.AddressAggregatedList)
		if incompleteList(page.GetWarning(), page.GetUnreachables()) || incompleteList(pair.Value.GetWarning(), nil) {
			return fmt.Errorf("incomplete GCP address list")
		}
		if err == iterator.Done {
			return nil
		}
		for _, ip := range pair.Value.GetAddresses() {
			if ip.GetStatus() == "" || ip.GetAddressType() == "" {
				return fmt.Errorf("missing GCP address status or type")
			}
			if ip.GetStatus() != "RESERVED" || ip.GetAddressType() != "EXTERNAL" || len(ip.GetUsers()) != 0 || ip.GetPurpose() != "" || ip.GetIpVersion() == "IPV6" {
				continue
			}
			addr, err := netip.ParseAddr(ip.GetAddress())
			if err != nil {
				return fmt.Errorf("missing or invalid GCP address")
			}
			if !addr.Is4() {
				continue
			}
			region := extractZone(pair.Key)
			if region == "" || ip.GetId() == 0 {
				return fmt.Errorf("missing GCP address identity or scope")
			}
			// https://cloud.google.com/vpc/pricing (unused static external IPv4)
			report.UnusedIPs = append(report.UnusedIPs, core.UnusedResource{
				ID: fmt.Sprint(ip.GetId()), Region: region, Type: "external-ip", Name: ip.GetName(), Tags: ip.GetLabels(), MonthlyCost: 0.01 * 730,
				Reason: "External IPv4 is RESERVED with no users. USD 0.01/hour for 730 hours",
			})
		}
	}
}

// UnusedIPs discards any partial page on failure. Never infer that a missing
// address was released just because another page was unavailable.
func (p *Provider) UnusedIPs(ctx context.Context) ([]fleet.Resource, error) {
	r := core.AuditReport{AccountID: p.projectID}
	if err := p.auditIPs(ctx, &r); err != nil {
		return nil, err
	}
	var out []fleet.Resource
	for _, ip := range r.UnusedIPs {
		out = append(out, fleet.Resource{ID: fmt.Sprintf("gcp/%s/%s/IP/%s", r.AccountID, ip.Region, ip.ID), Cloud: "gcp", Account: r.AccountID, Name: ip.Name, Location: ip.Region, Kind: "IP", Class: ip.Type, State: "unattached", Tags: fleet.SelectTags(ip.Tags), Hourly: fleet.USD(ip.MonthlyCost / 730), PriceSource: "GCP unused external IPv4 list rate"})
	}
	return out, nil
}
