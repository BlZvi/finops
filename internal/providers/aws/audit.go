package aws

import (
	"context"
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
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	// Check for untagged resources
	if opts.CheckUntagged {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resources, _ := p.getUntaggedResources(ctx, regions)
			mu.Lock()
			report.UntaggedResources = resources
			mu.Unlock()
		}()
	}

	// Check for stopped instances
	if opts.CheckStopped {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stopped, _ := p.getStoppedInstances(ctx, regions)
			mu.Lock()
			report.StoppedInstances = stopped
			mu.Unlock()
		}()
	}

	// Check for unused resources
	if opts.CheckUnused {
		wg.Add(1)
		go func() {
			defer wg.Done()
			volumes, _ := p.getUnusedVolumes(ctx, regions)
			eips, _ := p.getUnusedEIPs(ctx, regions)
			mu.Lock()
			report.UnusedVolumes = volumes
			report.UnusedIPs = eips
			mu.Unlock()
		}()
	}

	// Extended audits - run in parallel

	// NAT Gateways (always check - they're expensive)
	wg.Add(1)
	go func() {
		defer wg.Done()
		natGateways, _ := p.getNATGateways(ctx, regions)
		mu.Lock()
		report.IdleNATGateways = natGateways
		mu.Unlock()
	}()

	// Old EBS snapshots
	wg.Add(1)
	go func() {
		defer wg.Done()
		snapshots, _ := p.getOldSnapshots(ctx, regions, accountID)
		mu.Lock()
		report.OldSnapshots = snapshots
		mu.Unlock()
	}()

	// Idle RDS instances
	wg.Add(1)
	go func() {
		defer wg.Done()
		rdsInstances, _ := p.getIdleRDSInstances(ctx, regions)
		mu.Lock()
		report.IdleRDSInstances = rdsInstances
		mu.Unlock()
	}()

	// Over-provisioned ECS services
	wg.Add(1)
	go func() {
		defer wg.Done()
		ecsServices, _ := p.getOverProvisionedECS(ctx, regions)
		mu.Lock()
		report.OverProvisionedECS = ecsServices
		mu.Unlock()
	}()

	wg.Wait()

	// Check budget alerts
	alerts, err := p.getBudgetAlerts(ctx, accountID)
	if err == nil {
		report.BudgetAlerts = alerts
	}

	return report, nil
}

// getUntaggedResources finds resources missing required tags.
func (p *Provider) getUntaggedResources(ctx context.Context, regions []string) ([]core.UntaggedResource, error) {
	var resources []core.UntaggedResource
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, region := range regions {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			regionResources := p.getUntaggedResourcesInRegion(ctx, region)
			mu.Lock()
			resources = append(resources, regionResources...)
			mu.Unlock()
		}()
	}

	wg.Wait()
	return resources, nil
}

func (p *Provider) getUntaggedResourcesInRegion(ctx context.Context, region string) []core.UntaggedResource {
	var resources []core.UntaggedResource
	regionCfg := p.ConfigForRegion(region)

	// Check EC2 instances
	ec2Client := ec2.NewFromConfig(regionCfg)
	instances, err := ec2Client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{})
	if err == nil {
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
	if err == nil {
		for _, db := range dbInstances.DBInstances {
			// Get tags for RDS instance
			tagsResult, err := rdsClient.ListTagsForResource(ctx, &rds.ListTagsForResourceInput{
				ResourceName: db.DBInstanceArn,
			})
			if err != nil {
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
	if err == nil {
		for _, fn := range functions.Functions {
			tagsResult, err := lambdaClient.ListTags(ctx, &lambda.ListTagsInput{
				Resource: fn.FunctionArn,
			})
			if err != nil {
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
	if err == nil {
		for _, lb := range lbs.LoadBalancers {
			tagsResult, err := elbClient.DescribeTags(ctx, &elasticloadbalancingv2.DescribeTagsInput{
				ResourceArns: []string{aws.ToString(lb.LoadBalancerArn)},
			})
			if err != nil || len(tagsResult.TagDescriptions) == 0 {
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
func (p *Provider) getStoppedInstances(ctx context.Context, regions []string) ([]core.ComputeInstance, error) {
	var instances []core.ComputeInstance

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
			Filters: []ec2types.Filter{
				{
					Name:   aws.String("instance-state-name"),
					Values: []string{"stopped"},
				},
			},
		})
		if err != nil {
			continue
		}

		for _, r := range result.Reservations {
			for _, inst := range r.Instances {
				instance := core.ComputeInstance{
					ID:     aws.ToString(inst.InstanceId),
					Type:   string(inst.InstanceType),
					State:  string(inst.State.Name),
					Region: region,
					Name:   getTagValue(inst.Tags, "Name"),
					Tags:   make(map[string]string),
				}
				for _, tag := range inst.Tags {
					instance.Tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
				}
				instances = append(instances, instance)
			}
		}
	}

	return instances, nil
}

// getUnusedVolumes finds EBS volumes that are not attached.
func (p *Provider) getUnusedVolumes(ctx context.Context, regions []string) ([]core.UnusedResource, error) {
	var resources []core.UnusedResource

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{
			Filters: []ec2types.Filter{
				{
					Name:   aws.String("status"),
					Values: []string{"available"}, // Not attached
				},
			},
		})
		if err != nil {
			continue
		}

		for _, vol := range result.Volumes {
			resources = append(resources, core.UnusedResource{
				ID:     aws.ToString(vol.VolumeId),
				Type:   "ebs-volume",
				Region: region,
				Reason: "unattached",
			})
		}
	}

	return resources, nil
}

// getUnusedEIPs finds Elastic IPs that are not associated.
func (p *Provider) getUnusedEIPs(ctx context.Context, regions []string) ([]core.UnusedResource, error) {
	var resources []core.UnusedResource

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{})
		if err != nil {
			continue
		}

		for _, addr := range result.Addresses {
			if addr.AssociationId == nil {
				resources = append(resources, core.UnusedResource{
					ID:     aws.ToString(addr.AllocationId),
					Type:   "elastic-ip",
					Region: region,
					Reason: "not associated",
				})
			}
		}
	}

	return resources, nil
}

// Helper functions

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
