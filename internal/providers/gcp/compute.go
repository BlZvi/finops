package gcp

import (
	"context"
	"fmt"
	"strings"

	computev1 "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// GetComputeInstances retrieves all Compute Engine instances.
func (p *Provider) GetComputeInstances(ctx context.Context, accountID string, regions []string) ([]core.ComputeInstance, error) {
	c, err := computev1.NewInstancesRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, fmt.Errorf("failed to create compute client: %w", err)
	}
	defer c.Close()

	var instances []core.ComputeInstance

	req := &computepb.AggregatedListInstancesRequest{
		Project: accountID,
	}

	it := c.AggregatedList(ctx, req)
	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}

		for _, inst := range pair.Value.Instances {
			instances = append(instances, core.ComputeInstance{
				ID:     fmt.Sprintf("%d", inst.GetId()),
				Name:   inst.GetName(),
				Type:   extractMachineType(inst.GetMachineType()),
				State:  awsToGCPState(inst.GetStatus()),
				Region: extractZone(inst.GetZone()),
				Tags:   extractLabels(inst.GetLabels()),
			})
		}
	}

	return instances, nil
}

// GetComputeSummary retrieves a summary of Compute Engine instances.
func (p *Provider) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*core.ComputeInstanceSummary, error) {
	c, err := computev1.NewInstancesRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, fmt.Errorf("failed to create compute client: %w", err)
	}
	defer c.Close()

	summary := &core.ComputeInstanceSummary{
		ByRegion: make(map[string]map[string]int),
	}

	// GCP organizes instances by Zone, not Region directly in the aggregated list.
	// We'll aggregate them.

	req := &computepb.AggregatedListInstancesRequest{
		Project: accountID,
	}

	it := c.AggregatedList(ctx, req)
	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}

		// pair.Key is "zones/us-central1-a" or "regions/us-central1" (usually zones for instances)
		// pair.Value is InstancesScopedList

		scope := pair.Key
		instances := pair.Value.Instances

		if len(instances) == 0 {
			continue
		}

		// Extract region/zone from scope string "zones/xxx"
		location := scope
		if strings.HasPrefix(scope, "zones/") {
			location = strings.TrimPrefix(scope, "zones/")
		}

		// Initialize region map
		if summary.ByRegion[location] == nil {
			summary.ByRegion[location] = make(map[string]int)
		}

		for _, inst := range instances {
			state := awsToGCPState(inst.GetStatus())

			switch state {
			case "running":
				summary.Running++
			case "stopped":
				summary.Stopped++
			case "terminated":
				summary.Terminated++
			default:
				summary.Other++
			}

			summary.ByRegion[location][state]++
		}
	}

	return summary, nil
}

// RunAudit performs a FinOps audit for GCP.
func (p *Provider) RunAudit(ctx context.Context, accountID string, opts core.AuditOptions) (*core.AuditReport, error) {
	report := &core.AuditReport{
		AccountID: accountID,
	}

	// Basic implementation: Check for stopped instances
	// (Full audit would check disks, IPs, etc.)

	if opts.CheckStopped {
		c, err := computev1.NewInstancesRESTClient(ctx, p.clientOptions()...)
		if err == nil {
			defer c.Close()
			req := &computepb.AggregatedListInstancesRequest{
				Project: accountID,
			}
			it := c.AggregatedList(ctx, req)
			for {
				pair, err := it.Next()
				if err == iterator.Done {
					break
				}
				if err != nil {
					break
				}

				for _, inst := range pair.Value.Instances {
					if inst.GetStatus() == "TERMINATED" || inst.GetStatus() == "STOPPED" { // GCP uses TERMINATED for stopped VMs usually
						report.StoppedInstances = append(report.StoppedInstances, core.ComputeInstance{
							ID:     fmt.Sprintf("%d", inst.GetId()),
							Name:   inst.GetName(),
							Type:   extractMachineType(inst.GetMachineType()),
							State:  inst.GetStatus(),
							Region: extractZone(inst.GetZone()),
						})
					}
				}
			}
		}
	}

	return report, nil
}

func awsToGCPState(gcpStatus string) string {
	// GCP Statuses: PROVISIONING, STAGING, RUNNING, STOPPING, SUSPENDING, SUSPENDED, REPAIRING, TERMINATED
	switch gcpStatus {
	case "RUNNING":
		return "running"
	case "TERMINATED", "STOPPED": // TERMINATED is the standard "stopped" state in GCP API
		return "stopped"
	default:
		return strings.ToLower(gcpStatus)
	}
}

func extractMachineType(url string) string {
	// URL: https://www.googleapis.com/compute/v1/projects/proj/zones/zone/machineTypes/n1-standard-1
	parts := strings.Split(url, "/")
	return parts[len(parts)-1]
}

func extractZone(url string) string {
	// URL: https://www.googleapis.com/compute/v1/projects/proj/zones/us-central1-a
	parts := strings.Split(url, "/")
	return parts[len(parts)-1]
}

func extractLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return make(map[string]string)
	}
	return labels
}
