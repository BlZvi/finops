package aws

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// GetComputeInstances retrieves all EC2 instances in the specified regions.
func (p *Provider) GetComputeInstances(ctx context.Context, accountID string, regions []string) ([]core.ComputeInstance, error) {
	if len(regions) == 0 {
		var err error
		regions, err = p.getAllRegions(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get regions: %w", err)
		}
	}

	var instances []core.ComputeInstance

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{})
		if err != nil {
			// Skip inaccessible regions
			continue
		}

		for _, reservation := range result.Reservations {
			for _, inst := range reservation.Instances {
				instance := core.ComputeInstance{
					ID:     aws.ToString(inst.InstanceId),
					Type:   string(inst.InstanceType),
					State:  string(inst.State.Name),
					Region: region,
					Tags:   make(map[string]string),
				}

				// Extract tags
				for _, tag := range inst.Tags {
					key := aws.ToString(tag.Key)
					value := aws.ToString(tag.Value)
					instance.Tags[key] = value
					if key == "Name" {
						instance.Name = value
					}
				}

				instances = append(instances, instance)
			}
		}
	}

	return instances, nil
}

// GetComputeSummary retrieves a summary of EC2 instance states.
func (p *Provider) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*core.ComputeInstanceSummary, error) {
	if len(regions) == 0 {
		var err error
		regions, err = p.getAllRegions(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get regions: %w", err)
		}
	}

	summary := &core.ComputeInstanceSummary{
		ByRegion: make(map[string]map[string]int),
	}

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{})
		if err != nil {
			// Skip inaccessible regions
			continue
		}

		regionSummary := make(map[string]int)
		for _, reservation := range result.Reservations {
			for _, inst := range reservation.Instances {
				state := string(inst.State.Name)
				regionSummary[state]++

				switch inst.State.Name {
				case ec2types.InstanceStateNameRunning:
					summary.Running++
				case ec2types.InstanceStateNameStopped:
					summary.Stopped++
				case ec2types.InstanceStateNameTerminated:
					summary.Terminated++
				default:
					summary.Other++
				}
			}
		}

		if len(regionSummary) > 0 {
			summary.ByRegion[region] = regionSummary
		}
	}

	return summary, nil
}

// getAllRegions returns all available AWS regions.
func (p *Provider) getAllRegions(ctx context.Context) ([]string, error) {
	client := ec2.NewFromConfig(p.cfg)
	result, err := client.DescribeRegions(ctx, &ec2.DescribeRegionsInput{})
	if err != nil {
		// Return hardcoded fallback list
		return []string{
			"us-east-1", "us-east-2", "us-west-1", "us-west-2",
			"eu-west-1", "eu-west-2", "eu-west-3", "eu-central-1",
			"ap-northeast-1", "ap-northeast-2", "ap-southeast-1", "ap-southeast-2",
			"ap-south-1", "sa-east-1", "ca-central-1",
		}, nil
	}

	var regions []string
	for _, r := range result.Regions {
		regions = append(regions, aws.ToString(r.RegionName))
	}
	return regions, nil
}

// getAccessibleRegions returns regions accessible with current credentials.
func (p *Provider) getAccessibleRegions(ctx context.Context) ([]string, error) {
	allRegions, err := p.getAllRegions(ctx)
	if err != nil {
		return nil, err
	}

	var accessible []string
	for _, region := range allRegions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		// Try a lightweight API call to check access
		_, err := client.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{})
		if err == nil {
			accessible = append(accessible, region)
		}
	}

	return accessible, nil
}
