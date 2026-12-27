package azure

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

func (p *Provider) auditDisks(ctx context.Context, report *core.AuditReport) error {
	c, err := armcompute.NewDisksClient(report.AccountID, p.credential, p.clientOpts)
	if err != nil {
		return err
	}
	pages := c.NewListPager(nil)
	for pages.More() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		if page.Value == nil {
			return fmt.Errorf("missing Azure disks list")
		}
		for _, d := range page.Value {
			if d == nil || d.Properties == nil || d.Properties.DiskState == nil {
				return fmt.Errorf("missing Azure disk state")
			}
			if *d.Properties.DiskState != armcompute.DiskStateUnattached || d.ManagedBy != nil && *d.ManagedBy != "" || len(d.ManagedByExtended) != 0 {
				continue
			}
			r, err := azureBase(report.AccountID, d.ID, d.Name, d.Location, d.Tags)
			if err != nil {
				return err
			}
			if d.Properties.DiskSizeGB == nil || *d.Properties.DiskSizeGB <= 0 {
				return fmt.Errorf("missing Azure disk capacity")
			}
			kind := "managed disk"
			if d.SKU != nil && d.SKU.Name != nil {
				kind = string(*d.SKU.Name)
			}
			report.UnusedVolumes = append(report.UnusedVolumes, core.UnusedResource{
				ID: r.ID, Name: r.Name, Region: r.Location, Tags: r.Tags, Type: kind, SizeGB: int(*d.Properties.DiskSizeGB),
				Reason: kind + " reports Unattached and no managing VM. Check regional tier pricing",
			})
		}
	}
	return nil
}

type publicIP struct {
	ID, Name, Location *string
	SKU                struct{ Name, Tier string }
	Tags               map[string]*string
	Properties         *struct {
		ProvisioningState, PublicIPAllocationMethod, PublicIPAddressVersion, IPAddress             string
		IPConfiguration, NatGateway, LinkedPublicIPAddress, ServicePublicIPAddress, PublicIPPrefix *struct{}
	}
}

// Use the existing ARM authentication, retry and transport policies. Never send
// the bearer token to a different host or subscription on a continuation.
func (p *Provider) auditIPs(ctx context.Context, report *core.AuditReport) error {
	c, err := arm.NewClient("github.com/BlZvi/finops-dashboard", "v1.0.0", p.credential, p.clientOpts)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(c.Endpoint(), "/") + "/subscriptions/" + url.PathEscape(report.AccountID) + "/providers/Microsoft.Network/publicIPAddresses"
	seen := map[string]bool{}
	for next := endpoint + "?api-version=2025-01-01"; next != ""; {
		path, _, _ := strings.Cut(next, "?")
		if !strings.EqualFold(path, endpoint) || seen[next] {
			return fmt.Errorf("invalid Azure public IP continuation")
		}
		seen[next] = true
		req, err := runtime.NewRequest(ctx, http.MethodGet, next)
		if err != nil {
			return err
		}
		resp, err := c.Pipeline().Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return runtime.NewResponseError(resp)
		}
		var page struct {
			Value    []publicIP
			NextLink string
		}
		if err := runtime.UnmarshalAsJSON(resp, &page); err != nil {
			return err
		}
		if page.Value == nil {
			return fmt.Errorf("missing Azure public IP list")
		}
		for _, ip := range page.Value {
			props := ip.Properties
			if props == nil || props.ProvisioningState == "" {
				return fmt.Errorf("missing Azure public IP state")
			}
			if props.ProvisioningState != "Succeeded" || props.PublicIPAllocationMethod != "Static" ||
				props.PublicIPAddressVersion != "IPv4" || props.IPAddress == "" ||
				props.IPConfiguration != nil || props.NatGateway != nil || props.LinkedPublicIPAddress != nil ||
				props.ServicePublicIPAddress != nil || props.PublicIPPrefix != nil {
				continue
			}
			r, err := azureBase(report.AccountID, ip.ID, ip.Name, ip.Location, ip.Tags)
			if err != nil {
				return err
			}
			class := strings.TrimRight("public-ip/"+ip.SKU.Name+"/"+ip.SKU.Tier, "/")
			report.UnusedIPs = append(report.UnusedIPs, core.UnusedResource{ID: r.ID, Name: r.Name, Region: r.Location, Tags: r.Tags,
				Type: class, Reason: "Static Azure IPv4 has no IP configuration, NAT gateway or linked resource. Verify SKU pricing"})
		}
		next = page.NextLink
	}
	return nil
}

// UnusedIPs uses the same conservative eligibility rules as the scheduled audit.
func (p *Provider) UnusedIPs(ctx context.Context) ([]fleet.Resource, error) {
	r := core.AuditReport{AccountID: p.subscriptionID}
	if err := p.auditIPs(ctx, &r); err != nil {
		return nil, err
	}
	var out []fleet.Resource
	for _, ip := range r.UnusedIPs {
		out = append(out, fleet.Resource{ID: ip.ID, Cloud: "azure", Account: r.AccountID, Name: ip.Name, Location: ip.Region, Kind: "IP", Class: ip.Type, State: "unattached", Tags: fleet.SelectTags(ip.Tags)})
	}
	return out, nil
}
