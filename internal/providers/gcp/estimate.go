package gcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	computev1 "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	resourcemanager "cloud.google.com/go/resourcemanager/apiv3"
	"cloud.google.com/go/resourcemanager/apiv3/resourcemanagerpb"
	"google.golang.org/api/iterator"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Public USD on-demand rates in Iowa, checked 2026-12-24. Never substitute
// this limited rate card for actual billing data or another region's prices.
// https://cloud.google.com/products/compute/pricing/general-purpose
// https://cloud.google.com/compute/disks-image-pricing
const PriceDate = "2026-12-24"

func iowaVM(machine string) (float64, bool) {
	switch machine {
	case "e2-medium":
		return .03350571, true
	case "n2-standard-2":
		return .097118, true
	case "n2-standard-16":
		return .776944, true
	}
	parts := strings.Split(machine, "-")
	if len(parts) == 3 && parts[0] == "e2" && parts[1] == "standard" {
		switch parts[2] {
		case "2", "4", "8", "16", "32":
			n, _ := strconv.Atoi(parts[2])
			return float64(n) * .03350571, true
		}
	}
	if len(parts) != 4 || parts[1] != "custom" {
		return 0, false
	}
	cores, e1 := strconv.Atoi(parts[2])
	mib, e2 := strconv.Atoi(parts[3])
	if e1 != nil || e2 != nil || cores < 1 || mib < 1 {
		return 0, false
	}
	cpu, ram := float64(cores), float64(mib)/1024
	// Extended memory has separate pricing.
	if ram > cpu*8 {
		return 0, false
	}
	switch parts[0] {
	case "e2":
		return cpu*.02290217 + ram*.003069707, true
	case "n2":
		return cpu*.03319155 + ram*.00444885, true
	}
	return 0, false
}

func iowaDisk(d *computepb.Disk) (float64, bool) {
	gib := float64(d.GetSizeGb())
	if gib <= 0 || d.GetStoragePool() != "" || d.GetRegion() != "" {
		return 0, false
	}
	switch extractMachineType(d.GetType()) {
	case "pd-standard":
		return gib * .000054795, true
	case "pd-balanced":
		return gib * .000136986, true
	case "pd-ssd":
		return gib * .000232877, true
	case "hyperdisk-balanced":
		iops := max(0, d.GetProvisionedIops()-3000)
		throughput := max(0, d.GetProvisionedThroughput()-140)
		return gib*.000109589 + float64(iops)*.000006849 + float64(throughput)*.000054795, true
	}
	return 0, false
}

type inventoryLabels struct {
	project string
	keys    core.AllocationKeys
	labels  map[string]string
	created time.Time
}

func (p inventoryLabels) rate(labels map[string]string, created string) allocation.Rate {
	value := func(key string) (string, string) {
		if v := strings.TrimSpace(labels[key]); v != "" {
			return v, "resource"
		}
		if v := strings.TrimSpace(p.labels[key]); v != "" {
			return v, "project"
		}
		return "", "missing"
	}
	r := allocation.Rate{Group: allocation.Group{Cloud: "gcp", Account: p.project, Currency: "USD"}}
	r.Owner, r.OwnerFrom = value(p.keys.Owner)
	r.Project, r.ProjectFrom = value(p.keys.Project)
	r.TTL, r.TTLFrom = value(p.keys.TTL)
	r.Anchor, _ = time.Parse(time.RFC3339, created)
	r.Anchor = r.Anchor.UTC()
	if r.TTLFrom == "project" {
		r.Anchor = p.created
	}
	return r
}

func (p inventoryLabels) vm(v *computepb.Instance) allocation.Rate {
	r := p.rate(v.GetLabels(), v.GetCreationTimestamp())
	r.Kind = "VM"
	r.State = awsToGCPState(v.GetStatus())
	r.Class = extractMachineType(v.GetMachineType())
	if r.State == "stopped" {
		return r
	}
	s := v.GetScheduling()
	if r.State != "running" || !strings.HasPrefix(extractZone(v.GetZone()), "us-central1-") ||
		s.GetPreemptible() || (s.GetProvisioningModel() != "" && s.GetProvisioningModel() != "STANDARD") ||
		len(v.GetGuestAccelerators()) > 0 || len(s.GetNodeAffinities()) > 0 {
		r.Unpriced = true
		return r
	}
	var priced bool
	r.Hourly, priced = iowaVM(r.Class)
	r.Unpriced = !priced
	return r
}

func (p inventoryLabels) disk(d *computepb.Disk) allocation.Rate {
	r := p.rate(d.GetLabels(), d.GetCreationTimestamp())
	r.Kind = "Disk"
	r.Class = extractMachineType(d.GetType())
	r.GiB = d.GetSizeGb()
	r.State = "unattached"
	if len(d.GetUsers()) > 0 {
		r.State = "attached"
	}
	if !strings.HasPrefix(extractZone(d.GetZone()), "us-central1-") {
		r.Unpriced = true
		return r
	}
	var priced bool
	r.Hourly, priced = iowaDisk(d)
	r.Unpriced = !priced
	return r
}

// InventoryRates reads metadata only. No billing query, instance names,
// network details or unrelated label values are included in the result.
func (p *Provider) InventoryRates(ctx context.Context, keys core.AllocationKeys) ([]allocation.Rate, error) {
	return p.readInventory(ctx, keys, nil)
}

// Inventory is the explicit named export. Never expose the full label map.
func (p *Provider) Inventory(ctx context.Context) ([]fleet.Resource, error) {
	var resources []fleet.Resource
	keys, _ := core.Keys(nil)
	_, err := p.readInventory(ctx, keys, func(info inventoryLabels, rate allocation.Rate, zone, name, uid string, labels map[string]string, managed bool) {
		r := fleet.Resource{ID: fmt.Sprintf("gcp/%s/%s/%s/%s", p.projectID, zone, rate.Kind, uid), Cloud: "gcp", Account: p.projectID,
			Location: zone, Name: name, Kind: rate.Kind, State: rate.State, Class: rate.Class, GiB: float64(rate.GiB), Created: rate.Anchor,
			Cluster: labels["goog-k8s-cluster-name"], Managed: managed, Tags: fleet.SelectTags(labels), Defaults: fleet.SelectTags(info.labels), DefaultCreated: info.created}
		if !rate.Unpriced {
			r.Hourly = fleet.USD(rate.Hourly)
			r.PriceSource = "GCP Iowa " + PriceDate
		}
		resources = append(resources, r)
	})
	if err != nil {
		return nil, err
	}
	return resources, nil
}

func (p *Provider) readInventory(ctx context.Context, keys core.AllocationKeys, record func(inventoryLabels, allocation.Rate, string, string, string, map[string]string, bool)) ([]allocation.Rate, error) {
	pc, err := resourcemanager.NewProjectsRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = pc.Close() }()
	project, err := pc.GetProject(ctx, &resourcemanagerpb.GetProjectRequest{Name: "projects/" + p.projectID})
	if err != nil {
		return nil, fmt.Errorf("read project labels: %w", err)
	}
	info := inventoryLabels{project: p.projectID, keys: keys, labels: project.GetLabels()}
	if project.GetCreateTime() != nil {
		info.created = project.GetCreateTime().AsTime()
	}
	var rates []allocation.Rate
	if err := p.visitInstances(ctx, p.projectID, func(v *computepb.Instance) {
		r := info.vm(v)
		rates = append(rates, r)
		if record != nil {
			managed := v.GetDeletionProtection()
			for _, m := range v.GetMetadata().GetItems() {
				if m.GetKey() == "created-by" {
					managed = true
				}
			}
			r.Anchor, _ = time.Parse(time.RFC3339, v.GetCreationTimestamp())
			// Keep exceptional billing dimensions out of standard on-demand
			// inventory keys even when another VM shares this machine type.
			s := v.GetScheduling()
			if s.GetPreemptible() || s.GetProvisioningModel() != "" && s.GetProvisioningModel() != "STANDARD" {
				r.Class += "/non-standard"
			}
			if len(v.GetGuestAccelerators()) > 0 || len(s.GetNodeAffinities()) > 0 {
				r.Class += "/accelerator-or-host"
			}
			record(info, r, extractZone(v.GetZone()), v.GetName(), fmt.Sprint(v.GetId()), v.GetLabels(), managed)
		}
	}); err != nil {
		return nil, fmt.Errorf("read instances: %w", err)
	}
	disks, err := computev1.NewDisksRESTClient(ctx, p.clientOptions()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = disks.Close() }()
	it := disks.AggregatedList(ctx, &computepb.AggregatedListDisksRequest{Project: p.projectID})
	for {
		pair, err := it.Next()
		if err != nil && err != iterator.Done {
			return nil, fmt.Errorf("read disks: %w", err)
		}
		page, _ := it.Response.(*computepb.DiskAggregatedList)
		if incompleteList(page.GetWarning(), page.GetUnreachables()) || incompleteList(pair.Value.GetWarning(), nil) {
			return nil, fmt.Errorf("incomplete GCP disk list")
		}
		if err == iterator.Done {
			return rates, nil
		}
		for _, d := range pair.Value.GetDisks() {
			if d.GetId() == 0 || d.GetZone()+d.GetRegion() == "" || d.GetStatus() == "" {
				return nil, fmt.Errorf("missing GCP disk identity, location or state")
			}
			r := info.disk(d)
			if d.GetStatus() != "READY" && r.State == "unattached" {
				r.State = "unknown"
			}
			rates = append(rates, r)
			if record != nil {
				r.Anchor, _ = time.Parse(time.RFC3339, d.GetCreationTimestamp())
				if d.GetStoragePool() != "" {
					r.Class += "/pool"
				}
				record(info, r, extractZone(d.GetZone()+d.GetRegion()), d.GetName(), fmt.Sprint(d.GetId()), d.GetLabels(), d.GetLabels()["goog-gke-volume"] != "")
			}
		}
	}
}
