package azure

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// GetComputeInstances retrieves all VMs in the subscription.
func (p *Provider) GetComputeInstances(ctx context.Context, accountID string, regions []string) ([]core.ComputeInstance, error) {
	client, err := armcompute.NewVirtualMachinesClient(accountID, p.credential, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create VM client: %w", err)
	}

	var instances []core.ComputeInstance

	pager := client.NewListAllPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, vm := range page.Value {
			instance := core.ComputeInstance{
				ID:     *vm.ID,
				Name:   *vm.Name,
				Type:   string(*vm.Properties.HardwareProfile.VMSize),
				Region: *vm.Location,
				State:  "unknown",
				Tags:   make(map[string]string),
			}

			// Get power state from instance view
			if vm.Properties.InstanceView != nil {
				for _, status := range vm.Properties.InstanceView.Statuses {
					if status.Code != nil && len(*status.Code) > 11 && (*status.Code)[:11] == "PowerState/" {
						instance.State = (*status.Code)[11:]
						break
					}
				}
			}

			// Copy tags
			for k, v := range vm.Tags {
				if v != nil {
					instance.Tags[k] = *v
				}
			}

			instances = append(instances, instance)
		}
	}

	return instances, nil
}

// GetComputeSummary retrieves a summary of Azure VMs.
func (p *Provider) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*core.ComputeInstanceSummary, error) {
	client, err := armcompute.NewVirtualMachinesClient(accountID, p.credential, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create VM client: %w", err)
	}

	summary := &core.ComputeInstanceSummary{
		ByRegion: make(map[string]map[string]int),
	}

	pager := client.NewListAllPager(&armcompute.VirtualMachinesClientListAllOptions{
		StatusOnly: toPtr("true"),
	})

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, vm := range page.Value {
			region := *vm.Location
			state := "unknown"

			// Get power state
			if vm.Properties != nil && vm.Properties.InstanceView != nil {
				for _, status := range vm.Properties.InstanceView.Statuses {
					if status.Code != nil && len(*status.Code) > 11 && (*status.Code)[:11] == "PowerState/" {
						state = (*status.Code)[11:]
						break
					}
				}
			}

			// Initialize region map
			if summary.ByRegion[region] == nil {
				summary.ByRegion[region] = make(map[string]int)
			}
			summary.ByRegion[region][state]++

			// Update totals
			switch state {
			case "running":
				summary.Running++
			case "stopped", "deallocated":
				summary.Stopped++
			default:
				summary.Other++
			}
		}
	}

	return summary, nil
}

// RunAudit performs a FinOps audit for Azure.
func (p *Provider) RunAudit(ctx context.Context, accountID string, opts core.AuditOptions) (*core.AuditReport, error) {
	report := &core.AuditReport{
		AccountID: accountID,
	}
	fail := func(check string, err error) {
		report.Errors = append(report.Errors, core.AuditError{Check: check, Message: err.Error()})
	}

	if opts.CheckUnused {
		if err := p.auditDisks(ctx, report); err != nil {
			fail(core.CheckVolumes, err)
		}
		if err := p.auditIPs(ctx, report); err != nil {
			fail(core.CheckIPs, err)
		}
	}

	// Check for stopped/deallocated VMs
	if opts.CheckStopped {
		client, err := armcompute.NewVirtualMachinesClient(accountID, p.credential, p.clientOpts)
		if err != nil {
			fail(core.CheckVMs, err)
		} else {
			pager := client.NewListAllPager(&armcompute.VirtualMachinesClientListAllOptions{
				StatusOnly: toPtr("true"),
			})

			for pager.More() {
				page, err := pager.NextPage(ctx)
				if err != nil {
					fail(core.CheckVMs, err)
					break
				}

				for _, vm := range page.Value {
					state := "unknown"
					if vm.Properties != nil && vm.Properties.InstanceView != nil {
						for _, status := range vm.Properties.InstanceView.Statuses {
							if status.Code != nil && len(*status.Code) > 11 && (*status.Code)[:11] == "PowerState/" {
								state = (*status.Code)[11:]
								break
							}
						}
					}

					if state == "stopped" || state == "deallocated" {
						vmSize := ""
						if vm.Properties != nil && vm.Properties.HardwareProfile != nil {
							vmSize = string(*vm.Properties.HardwareProfile.VMSize)
						}

						tags := map[string]string{}
						for k, v := range vm.Tags {
							if v != nil {
								tags[k] = *v
							}
						}
						report.StoppedInstances = append(report.StoppedInstances, core.ComputeInstance{
							ID:     *vm.ID,
							Name:   *vm.Name,
							Type:   vmSize,
							State:  state,
							Region: *vm.Location,
							Tags:   tags,
						})
					}
				}
			}
		}
	}

	// Check for untagged resources
	if opts.CheckUntagged {
		// Check VMs without required tags
		client, err := armcompute.NewVirtualMachinesClient(accountID, p.credential, p.clientOpts)
		if err != nil {
			fail(core.CheckTags, err)
		} else {
			pager := client.NewListAllPager(nil)
			requiredTags := []string{"Name", "Environment", "Owner"}

			for pager.More() {
				page, err := pager.NextPage(ctx)
				if err != nil {
					fail(core.CheckTags, err)
					break
				}

				for _, vm := range page.Value {
					var missingTags []string
					for _, tag := range requiredTags {
						if _, exists := vm.Tags[tag]; !exists {
							missingTags = append(missingTags, tag)
						}
					}

					if len(missingTags) > 0 {
						report.UntaggedResources = append(report.UntaggedResources, core.UntaggedResource{
							ID:          *vm.ID,
							Type:        "virtualMachine",
							Region:      *vm.Location,
							Name:        *vm.Name,
							MissingTags: missingTags,
						})
					}
				}
			}
		}
	}

	return report, nil
}
