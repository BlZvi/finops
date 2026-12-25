package azure

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

func azureBase(account string, id, name, location *string, tags map[string]*string) (fleet.Resource, error) {
	if id == nil || location == nil || name == nil || !strings.HasPrefix(strings.ToLower(*id), "/subscriptions/"+strings.ToLower(account)+"/") {
		return fleet.Resource{}, fmt.Errorf("missing Azure resource identity or wrong subscription")
	}
	raw := map[string]string{}
	managed := false
	for k, v := range tags {
		if v != nil {
			raw[k] = *v
		}
		if strings.HasPrefix(strings.ToLower(k), "aks-") {
			managed = true
		}
	}
	return fleet.Resource{ID: *id, Cloud: "azure", Account: account, Name: *name, Location: *location, State: "unknown", Cluster: raw["aks-managed-cluster-name"], Managed: managed, Tags: fleet.SelectTags(raw)}, nil
}

func azureVM(account string, vm *armcompute.VirtualMachine) (fleet.Resource, error) {
	r, err := azureBase(account, vm.ID, vm.Name, vm.Location, vm.Tags)
	if err != nil {
		return r, err
	}
	r.Kind = "VM"
	if p := vm.Properties; p != nil {
		if p.HardwareProfile != nil && p.HardwareProfile.VMSize != nil {
			r.Class = string(*p.HardwareProfile.VMSize)
		}
		if p.Priority != nil {
			r.Class += "/" + string(*p.Priority)
		}
		if p.StorageProfile != nil && p.StorageProfile.OSDisk != nil && p.StorageProfile.OSDisk.OSType != nil {
			r.Class += "/" + string(*p.StorageProfile.OSDisk.OSType)
		}
		if p.TimeCreated != nil {
			r.Created = *p.TimeCreated
		}
		if p.VirtualMachineScaleSet != nil {
			r.Managed = true
		}
		if p.InstanceView != nil {
			for _, st := range p.InstanceView.Statuses {
				if st != nil && st.Code != nil && strings.HasPrefix(*st.Code, "PowerState/") {
					r.State = strings.ToLower(strings.TrimPrefix(*st.Code, "PowerState/"))
				}
			}
		}
	}
	return r, nil
}

func (p *Provider) Inventory(ctx context.Context) ([]fleet.Resource, error) {
	id := p.subscriptionID
	if id == "" {
		return nil, fmt.Errorf("an Azure subscription is required")
	}
	client, err := armcompute.NewVirtualMachinesClient(id, p.credential, nil)
	if err != nil {
		return nil, err
	}
	var out []fleet.Resource
	vms := client.NewListAllPager(&armcompute.VirtualMachinesClientListAllOptions{StatusOnly: toPtr("true")})
	for vms.More() {
		page, err := vms.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, vm := range page.Value {
			r, err := azureVM(id, vm)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	disks, err := armcompute.NewDisksClient(id, p.credential, nil)
	if err != nil {
		return nil, err
	}
	pager := disks.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, d := range page.Value {
			r, err := azureBase(id, d.ID, d.Name, d.Location, d.Tags)
			if err != nil {
				return nil, err
			}
			r.Kind = "Disk"
			if d.SKU != nil && d.SKU.Name != nil {
				r.Class = string(*d.SKU.Name)
			}
			if prop := d.Properties; prop != nil {
				if prop.DiskSizeGB != nil {
					r.GiB = float64(*prop.DiskSizeGB)
					r.Class += fmt.Sprintf("/%d-GiB", *prop.DiskSizeGB)
				}
				if prop.TimeCreated != nil {
					r.Created = *prop.TimeCreated
				}
				if prop.DiskState != nil {
					r.State = strings.ToLower(string(*prop.DiskState))
				}
			}
			out = append(out, r)
		}
	}
	return out, nil
}
