package aws

import (
	"context"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// RequiredTags defines the tags that should be present on all resources.
var RequiredTags = []string{"Name", "Environment", "Owner"}

// RunAudit performs a FinOps audit and returns the report.
func (p *Provider) RunAudit(ctx context.Context, accountID string, opts core.AuditOptions) (*core.AuditReport, error) {
	regions := opts.Regions
	if len(regions) == 0 {
		var err error
		regions, err = p.getAllRegions(ctx)
		if err != nil {
			return nil, err
		}
	}

	report := &core.AuditReport{
		AccountID: accountID,
		Regions:   regions,
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	fail := func(check, region string, err error) {
		mu.Lock()
		defer mu.Unlock()
		report.Errors = append(report.Errors, core.AuditError{Check: check, Region: region, Message: err.Error()})
	}

	if opts.CheckUntagged {
		wg.Go(func() { report.UntaggedResources = p.getUntaggedResources(ctx, regions, fail) })
	}
	if opts.CheckStopped {
		wg.Go(func() { report.StoppedInstances = eachRegion(ctx, regions, core.CheckVMs, fail, p.getStoppedInstances) })
	}
	if opts.CheckUnused {
		wg.Go(func() { report.UnusedVolumes = eachRegion(ctx, regions, core.CheckVolumes, fail, p.getUnusedVolumes) })
		wg.Go(func() { report.GP2Volumes = eachRegion(ctx, regions, core.CheckGP2, fail, p.getGP2Volumes) })
		wg.Go(func() { report.UnusedIPs = eachRegion(ctx, regions, core.CheckIPs, fail, p.getUnusedEIPs) })
	}
	// Extended audits always run.
	wg.Go(func() { report.IdleNATGateways = eachRegion(ctx, regions, core.CheckNAT, fail, p.getNATGateways) })
	wg.Go(func() {
		report.OldSnapshots = eachRegion(ctx, regions, core.CheckSnapshots, fail, func(ctx context.Context, region string) ([]core.SnapshotInfo, error) {
			return p.getOldSnapshots(ctx, region, accountID)
		})
	})
	wg.Go(func() {
		report.IdleRDSInstances = eachRegion(ctx, regions, core.CheckDatabases, fail, p.getIdleRDSInstances)
	})
	wg.Go(func() {
		report.OverProvisionedECS = eachRegion(ctx, regions, core.CheckECS, fail, p.getOverProvisionedECS)
	})
	wg.Wait()

	alerts, err := p.getBudgetAlerts(ctx, accountID)
	if err != nil {
		fail(core.CheckBudgets, "", err)
	}
	report.BudgetAlerts = alerts

	return report, nil
}

// eachRegion collects list over all regions. A failing region is reported and skipped.
func eachRegion[T any](ctx context.Context, regions []string, check string, fail func(check, region string, err error),
	list func(context.Context, string) ([]T, error)) []T {
	var out []T
	for _, region := range regions {
		items, err := list(ctx, region)
		if err != nil {
			fail(check, region, err)
		}
		out = append(out, items...)
	}
	return out
}

// getUntaggedResources finds resources missing required tags.
func (p *Provider) getUntaggedResources(ctx context.Context, regions []string, fail func(check, region string, err error)) []core.UntaggedResource {
	var resources []core.UntaggedResource
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, region := range regions {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			regionResources := p.getUntaggedResourcesInRegion(ctx, region, func(err error) { fail(core.CheckTags, region, err) })
			mu.Lock()
			resources = append(resources, regionResources...)
			mu.Unlock()
		}()
	}

	wg.Wait()
	return resources
}

func (p *Provider) getUntaggedResourcesInRegion(ctx context.Context, region string, fail func(error)) []core.UntaggedResource {
	var resources []core.UntaggedResource
	regionCfg := p.ConfigForRegion(region)

	// Check EC2 instances
	ec2Client := ec2.NewFromConfig(regionCfg)
	instances, err := ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{})
	if err != nil {
		fail(err)
	} else {
		for _, r := range instances.Reservations {
			for _, inst := range r.Instances {
				// Skip terminated instances
				if inst.State.Name == ec2types.InstanceStateNameTerminated {
					continue
				}

				missing := getMissingTags(inst.Tags)
				if len(missing) > 0 {
					name := getTagValue(inst.Tags, "Name")
					resources = append(resources, core.UntaggedResource{
						ID:          aws.ToString(inst.InstanceId),
						Type:        "ec2-instance",
						Region:      region,
						Name:        name,
						MissingTags: missing,
					})
				}
			}
		}
	}

	// Check RDS instances
	rdsClient := rds.NewFromConfig(regionCfg)
	dbInstances, err := rdsClient.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{})
	if err != nil {
		fail(err)
	} else {
		for _, db := range dbInstances.DBInstances {
			// Get tags for RDS instance
			tagsResult, err := rdsClient.ListTagsForResource(ctx, &rds.ListTagsForResourceInput{
				ResourceName: db.DBInstanceArn,
			})
			if err != nil {
				fail(err)
				continue
			}

			tags := convertRDSTags(tagsResult.TagList)
			missing := getMissingTagsFromMap(tags)
			if len(missing) > 0 {
				resources = append(resources, core.UntaggedResource{
					ID:          aws.ToString(db.DBInstanceIdentifier),
					Type:        "rds-instance",
					Region:      region,
					Name:        aws.ToString(db.DBInstanceIdentifier),
					MissingTags: missing,
				})
			}
		}
	}

	// Check Lambda functions
	lambdaClient := lambda.NewFromConfig(regionCfg)
	functions, err := lambdaClient.ListFunctions(ctx, &lambda.ListFunctionsInput{})
	if err != nil {
		fail(err)
	} else {
		for _, fn := range functions.Functions {
			tagsResult, err := lambdaClient.ListTags(ctx, &lambda.ListTagsInput{
				Resource: fn.FunctionArn,
			})
			if err != nil {
				fail(err)
				continue
			}

			missing := getMissingTagsFromMap(tagsResult.Tags)
			if len(missing) > 0 {
				resources = append(resources, core.UntaggedResource{
					ID:          aws.ToString(fn.FunctionName),
					Type:        "lambda-function",
					Region:      region,
					Name:        aws.ToString(fn.FunctionName),
					MissingTags: missing,
				})
			}
		}
	}

	// Check ELBs
	elbClient := elasticloadbalancingv2.NewFromConfig(regionCfg)
	lbs, err := elbClient.DescribeLoadBalancers(ctx, &elasticloadbalancingv2.DescribeLoadBalancersInput{})
	if err != nil {
		fail(err)
	} else {
		for _, lb := range lbs.LoadBalancers {
			tagsResult, err := elbClient.DescribeTags(ctx, &elasticloadbalancingv2.DescribeTagsInput{
				ResourceArns: []string{aws.ToString(lb.LoadBalancerArn)},
			})
			if err != nil {
				fail(err)
				continue
			}
			if len(tagsResult.TagDescriptions) == 0 {
				continue
			}

			tags := convertELBTags(tagsResult.TagDescriptions[0].Tags)
			missing := getMissingTagsFromMap(tags)
			if len(missing) > 0 {
				resources = append(resources, core.UntaggedResource{
					ID:          aws.ToString(lb.LoadBalancerName),
					Type:        "load-balancer",
					Region:      region,
					Name:        aws.ToString(lb.LoadBalancerName),
					MissingTags: missing,
				})
			}
		}
	}

	return resources
}

// getStoppedInstances finds EC2 instances in stopped state.
func (p *Provider) getStoppedInstances(ctx context.Context, region string) ([]core.ComputeInstance, error) {
	var instances []core.ComputeInstance
	pages := ec2.NewDescribeInstancesPaginator(ec2.NewFromConfig(p.ConfigForRegion(region)), &ec2.DescribeInstancesInput{
		Filters: []ec2types.Filter{{Name: aws.String("instance-state-name"), Values: []string{"stopped"}}},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return instances, err
		}
		for _, r := range page.Reservations {
			for _, inst := range r.Instances {
				instances = append(instances, core.ComputeInstance{
					ID:     aws.ToString(inst.InstanceId),
					Type:   string(inst.InstanceType),
					State:  "stopped",
					Region: region,
					Name:   getTagValue(inst.Tags, "Name"),
					Tags:   ec2TagMap(inst.Tags),
				})
			}
		}
	}
	return instances, nil
}

// getUnusedVolumes finds EBS volumes that are not attached.
func (p *Provider) getUnusedVolumes(ctx context.Context, region string) ([]core.UnusedResource, error) {
	var resources []core.UnusedResource
	pages := ec2.NewDescribeVolumesPaginator(ec2.NewFromConfig(p.ConfigForRegion(region)), &ec2.DescribeVolumesInput{
		Filters: []ec2types.Filter{{Name: aws.String("status"), Values: []string{"available"}}}, // not attached
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return resources, err
		}
		for _, vol := range page.Volumes {
			if vol.State != ec2types.VolumeStateAvailable || len(vol.Attachments) != 0 {
				continue
			}
			size := int(aws.ToInt32(vol.Size))
			resources = append(resources, core.UnusedResource{
				ID:          aws.ToString(vol.VolumeId),
				Type:        "ebs-volume",
				Region:      region,
				Reason:      fmt.Sprintf("EBS %s is available with no attachments. Approximate us-east-1 capacity rate", vol.VolumeType),
				Name:        getTagValue(vol.Tags, "Name"),
				Tags:        ec2TagMap(vol.Tags),
				SizeGB:      size,
				MonthlyCost: float64(size) * volumeCostPerGBMonth(vol.VolumeType),
			})
		}
	}
	return resources, nil
}

// Query attached gp2 separately so a failed page cannot resolve old migration
// findings or invalidate a successful unattached volume scan.
func (p *Provider) getGP2Volumes(ctx context.Context, region string) ([]core.GP2Volume, error) {
	var out []core.GP2Volume
	pages := ec2.NewDescribeVolumesPaginator(ec2.NewFromConfig(p.ConfigForRegion(region)), &ec2.DescribeVolumesInput{
		Filters: []ec2types.Filter{{Name: aws.String("status"), Values: []string{"in-use"}}, {Name: aws.String("volume-type"), Values: []string{"gp2"}}},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return out, err
		}
		for _, v := range page.Volumes {
			if v.VolumeType != ec2types.VolumeTypeGp2 || v.State != ec2types.VolumeStateInUse || v.OutpostArn != nil {
				continue
			}
			size := int(aws.ToInt32(v.Size))
			if size <= 0 || aws.ToString(v.VolumeId) == "" {
				return out, fmt.Errorf("missing gp2 volume identity or size")
			}
			zone := aws.ToString(v.AvailabilityZone)
			standard := region == "us-east-1" && len(zone) == len(region)+1 && zone[:len(region)] == region && zone[len(region)] >= 'a' && zone[len(region)] <= 'z'
			reason, saving := fleet.GP3Review(size, standard)
			if reason == "" {
				continue
			}
			candidate := core.GP2Volume{ID: *v.VolumeId, Name: getTagValue(v.Tags, "Name"), Region: region, Tags: ec2TagMap(v.Tags),
				Reason: reason, MonthlySaving: saving}
			out = append(out, candidate)
		}
	}
	return out, nil
}

// getUnusedEIPs finds Elastic IPs that are not associated.
func (p *Provider) getUnusedEIPs(ctx context.Context, region string) ([]core.UnusedResource, error) {
	result, err := ec2.NewFromConfig(p.ConfigForRegion(region)).DescribeAddresses(ctx, &ec2.DescribeAddressesInput{})
	if err != nil {
		return nil, err
	}
	var resources []core.UnusedResource
	for _, addr := range result.Addresses {
		if addr.AssociationId == nil {
			resources = append(resources, core.UnusedResource{
				ID:          aws.ToString(addr.AllocationId),
				Type:        "elastic-ip",
				Region:      region,
				Reason:      "not associated",
				Name:        getTagValue(addr.Tags, "Name"),
				Tags:        ec2TagMap(addr.Tags),
				MonthlyCost: publicIPHourlyCost * hoursPerMonth,
			})
		}
	}
	return resources, nil
}

// Helper functions

func ec2TagMap(tags []ec2types.Tag) map[string]string {
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m
}

func getMissingTags(tags []ec2types.Tag) []string {
	tagMap := make(map[string]bool)
	for _, t := range tags {
		tagMap[aws.ToString(t.Key)] = true
	}

	var missing []string
	for _, required := range RequiredTags {
		if !tagMap[required] {
			missing = append(missing, required)
		}
	}
	return missing
}

func getMissingTagsFromMap(tags map[string]string) []string {
	var missing []string
	for _, required := range RequiredTags {
		if _, ok := tags[required]; !ok {
			missing = append(missing, required)
		}
	}
	return missing
}

func getTagValue(tags []ec2types.Tag, key string) string {
	for _, t := range tags {
		if aws.ToString(t.Key) == key {
			return aws.ToString(t.Value)
		}
	}
	return ""
}

func convertRDSTags(tags []rdstypes.Tag) map[string]string {
	result := make(map[string]string)
	for _, t := range tags {
		result[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return result
}

func convertELBTags(tags []elbtypes.Tag) map[string]string {
	result := make(map[string]string)
	for _, t := range tags {
		result[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return result
}
