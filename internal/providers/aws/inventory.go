package aws

import (
	"context"
	"fmt"
	"strings"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func awsTags(tags []types.Tag) (map[string]string, string, bool) {
	m := map[string]string{}
	var cluster string
	var managed bool
	for _, tag := range tags {
		k, v := aws.ToString(tag.Key), aws.ToString(tag.Value)
		m[k] = v
		if k == "eks:cluster-name" || k == "aws:eks:cluster-name" {
			cluster = v
		}
		if strings.HasPrefix(k, "kubernetes.io/cluster/") {
			cluster = strings.TrimPrefix(k, "kubernetes.io/cluster/")
		}
		if strings.HasPrefix(k, "aws:autoscaling:") || strings.HasPrefix(k, "aws:cloudformation:") || strings.HasPrefix(k, "eks:") || strings.HasPrefix(k, "aws:eks:") || strings.HasPrefix(k, "kubernetes.io/cluster/") {
			managed = true
		}
	}
	return m, cluster, managed
}

func ec2Resource(account, region string, i types.Instance) fleet.Resource {
	tags, cluster, managed := awsTags(i.Tags)
	id := aws.ToString(i.InstanceId)
	name := tags["Name"]
	if name == "" {
		name = id
	}
	state := "unknown"
	if i.State != nil {
		state = string(i.State.Name)
	}
	class := string(i.InstanceType)
	if i.InstanceLifecycle != "" {
		class += "/" + string(i.InstanceLifecycle)
	}
	if i.PlatformDetails != nil {
		class += "/" + *i.PlatformDetails
	}
	if i.Placement != nil && i.Placement.Tenancy != "" && i.Placement.Tenancy != types.TenancyDefault {
		class += "/" + string(i.Placement.Tenancy)
	}
	if i.OutpostArn != nil || i.Placement != nil && i.Placement.AvailabilityZone != nil && len(*i.Placement.AvailabilityZone) != len(region)+1 {
		class += "/special-zone"
	}
	// LaunchTime may change after a restart. Do not use it as the
	// creation time for a relative shutdown policy.
	return fleet.Resource{ID: "aws/" + account + "/" + region + "/instance/" + id, Name: name, Cloud: "aws", Account: account, Location: region, Class: class, Kind: "VM", State: state, Cluster: cluster, Managed: managed, Tags: fleet.SelectTags(tags)}
}

func ebsResource(account, region string, v types.Volume) fleet.Resource {
	tags, cluster, managed := awsTags(v.Tags)
	id := aws.ToString(v.VolumeId)
	state := string(v.State)
	if state == "available" && len(v.Attachments) == 0 {
		state = "unattached"
	} else if state == "in-use" {
		state = "attached"
	}
	class := string(v.VolumeType)
	if v.Iops != nil {
		class += fmt.Sprintf("/%d-iops", *v.Iops)
	}
	if v.Throughput != nil {
		class += fmt.Sprintf("/%d-MBps", *v.Throughput)
	}
	if v.OutpostArn != nil || v.AvailabilityZone != nil && len(*v.AvailabilityZone) != len(region)+1 {
		class += "/special-zone"
	}
	return fleet.Resource{ID: "aws/" + account + "/" + region + "/volume/" + id, Name: id, Cloud: "aws", Account: account, Location: region, Class: class, Kind: "Disk", GiB: float64(aws.ToInt32(v.Size)), Created: aws.ToTime(v.CreateTime), State: state, Cluster: cluster, Managed: managed, Tags: fleet.SelectTags(tags)}
}

// Inventory refuses unexpected identities and incomplete pages. Regions
// are explicit to avoid silently expanding a read to an entire organization.
func (p *Provider) Inventory(ctx context.Context, account string, regions []string) ([]fleet.Resource, error) {
	accounts, err := p.GetAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if len(accounts) != 1 || accounts[0].ID != account || len(regions) == 0 {
		return nil, fmt.Errorf("check AWS account and regions")
	}
	var items []fleet.Resource
	for _, region := range regions {
		client := ec2.NewFromConfig(p.ConfigForRegion(region))
		vms := ec2.NewDescribeInstancesPaginator(client, &ec2.DescribeInstancesInput{})
		for vms.HasMorePages() {
			page, err := vms.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("%s instances: %w", region, err)
			}
			for _, res := range page.Reservations {
				if res.OwnerId != nil && *res.OwnerId != account {
					return nil, fmt.Errorf("%s: EC2 reservation belongs to a different account", region)
				}
				for _, i := range res.Instances {
					if aws.ToString(i.InstanceId) == "" {
						return nil, fmt.Errorf("%s: missing EC2 instance ID", region)
					}
					if i.State == nil || i.State.Name != types.InstanceStateNameTerminated {
						items = append(items, ec2Resource(account, region, i))
					}
				}
			}
		}
		disks := ec2.NewDescribeVolumesPaginator(client, &ec2.DescribeVolumesInput{})
		for disks.HasMorePages() {
			page, err := disks.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("%s volumes: %w", region, err)
			}
			for _, v := range page.Volumes {
				if aws.ToString(v.VolumeId) == "" {
					return nil, fmt.Errorf("%s: missing EBS volume ID", region)
				}
				items = append(items, ebsResource(account, region, v))
			}
		}
	}
	return items, nil
}
