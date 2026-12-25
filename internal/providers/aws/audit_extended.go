package aws

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Rough us-east-1 list prices. Estimates only: they ignore discounts and regional differences.
const (
	hoursPerMonth          = 730
	natGatewayHourlyCost   = 0.045
	publicIPHourlyCost     = 0.005
	snapshotCostPerGBMonth = 0.05
	rdsStorageCostPerGB    = 0.115
)

func volumeCostPerGBMonth(t ec2types.VolumeType) float64 {
	switch t {
	case ec2types.VolumeTypeGp2:
		return 0.10
	case ec2types.VolumeTypeIo1, ec2types.VolumeTypeIo2:
		return 0.125 // provisioned IOPS are billed on top
	case ec2types.VolumeTypeSt1:
		return 0.045
	case ec2types.VolumeTypeSc1:
		return 0.015
	case ec2types.VolumeTypeStandard:
		return 0.05
	}
	return 0.08 // gp3
}

// Thresholds
const (
	snapshotAgeThresholdDays = 90 // Snapshots older than this are flagged
	rdsStoppedThresholdDays  = 7  // RDS stopped for more than this is flagged
	ecsIdleCPUThreshold      = 10 // CPU utilization below this is considered idle
	ecsIdleMemThreshold      = 20 // Memory utilization below this is considered idle
)

// getNATGateways lists every running NAT gateway with its fixed cost. Traffic is not checked.
func (p *Provider) getNATGateways(ctx context.Context, region string) ([]core.NATGatewayInfo, error) {
	var gateways []core.NATGatewayInfo
	pages := ec2.NewDescribeNatGatewaysPaginator(ec2.NewFromConfig(p.ConfigForRegion(region)), &ec2.DescribeNatGatewaysInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return gateways, err
		}
		for _, nat := range page.NatGateways {
			if nat.State != "available" {
				continue
			}
			gateways = append(gateways, core.NATGatewayInfo{
				ID:               aws.ToString(nat.NatGatewayId),
				Region:           region,
				State:            string(nat.State),
				VPCID:            aws.ToString(nat.VpcId),
				SubnetID:         aws.ToString(nat.SubnetId),
				HourlyCost:       natGatewayHourlyCost,
				PotentialSavings: natGatewayHourlyCost * hoursPerMonth,
				Tags:             ec2TagMap(nat.Tags),
			})
		}
	}
	return gateways, nil
}

// getOldSnapshots finds EBS snapshots owned by the account and older than the threshold.
func (p *Provider) getOldSnapshots(ctx context.Context, region, accountID string) ([]core.SnapshotInfo, error) {
	var snapshots []core.SnapshotInfo
	cutoff := time.Now().AddDate(0, 0, -snapshotAgeThresholdDays)
	pages := ec2.NewDescribeSnapshotsPaginator(ec2.NewFromConfig(p.ConfigForRegion(region)), &ec2.DescribeSnapshotsInput{
		OwnerIds: []string{accountID},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return snapshots, err
		}
		for _, snap := range page.Snapshots {
			if snap.StartTime == nil || snap.StartTime.After(cutoff) {
				continue
			}
			size := int(aws.ToInt32(snap.VolumeSize))
			snapshots = append(snapshots, core.SnapshotInfo{
				ID:          aws.ToString(snap.SnapshotId),
				Region:      region,
				VolumeID:    aws.ToString(snap.VolumeId),
				VolumeSize:  size,
				CreatedTime: *snap.StartTime,
				Age:         int(time.Since(*snap.StartTime).Hours() / 24),
				Description: aws.ToString(snap.Description),
				Cost:        float64(size) * snapshotCostPerGBMonth,
				Tags:        ec2TagMap(snap.Tags),
			})
		}
	}
	return snapshots, nil
}

// getIdleRDSInstances finds stopped RDS instances. AWS restarts them after 7 days.
func (p *Provider) getIdleRDSInstances(ctx context.Context, region string) ([]core.RDSInstanceInfo, error) {
	var instances []core.RDSInstanceInfo
	pages := rds.NewDescribeDBInstancesPaginator(rds.NewFromConfig(p.ConfigForRegion(region)), &rds.DescribeDBInstancesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return instances, err
		}
		for _, db := range page.DBInstances {
			if aws.ToString(db.DBInstanceStatus) != "stopped" {
				continue
			}
			storage := int(aws.ToInt32(db.AllocatedStorage))
			instances = append(instances, core.RDSInstanceInfo{
				ID:            aws.ToString(db.DBInstanceIdentifier),
				Engine:        aws.ToString(db.Engine),
				InstanceClass: aws.ToString(db.DBInstanceClass),
				Region:        region,
				Status:        "stopped",
				StorageGB:     storage,
				HourlyCost:    estimateRDSHourlyCost(aws.ToString(db.DBInstanceClass)),
				DaysStopped:   1, // AWS does not say since when; at least today
				Tags:          convertRDSTags(db.TagList),
				MonthlyCost:   float64(storage) * rdsStorageCostPerGB,
			})
		}
	}
	return instances, nil
}

// getOverProvisionedECS finds ECS services running far fewer tasks than desired.
func (p *Provider) getOverProvisionedECS(ctx context.Context, region string) ([]core.ECSServiceInfo, error) {
	var services []core.ECSServiceInfo
	client := ecs.NewFromConfig(p.ConfigForRegion(region))
	clusters := ecs.NewListClustersPaginator(client, &ecs.ListClustersInput{})
	for clusters.HasMorePages() {
		page, err := clusters.NextPage(ctx)
		if err != nil {
			return services, err
		}
		for _, clusterArn := range page.ClusterArns {
			// 10 per page is also the most DescribeServices accepts.
			list := ecs.NewListServicesPaginator(client, &ecs.ListServicesInput{Cluster: aws.String(clusterArn), MaxResults: aws.Int32(10)})
			for list.HasMorePages() {
				svcs, err := list.NextPage(ctx)
				if err != nil {
					return services, err
				}
				if len(svcs.ServiceArns) == 0 {
					continue
				}
				desc, err := client.DescribeServices(ctx, &ecs.DescribeServicesInput{Cluster: aws.String(clusterArn), Services: svcs.ServiceArns})
				if err != nil {
					return services, err
				}
				for _, svc := range desc.Services {
					service := core.ECSServiceInfo{
						ClusterName:    extractNameFromArn(clusterArn),
						ServiceName:    aws.ToString(svc.ServiceName),
						Region:         region,
						DesiredCount:   int(svc.DesiredCount),
						RunningCount:   int(svc.RunningCount),
						TaskDefinition: aws.ToString(svc.TaskDefinition),
						LaunchType:     string(svc.LaunchType),
					}
					if service.DesiredCount > 0 && service.RunningCount == 0 {
						service.IsIdle = true
						service.Recommendation = "Service has desired tasks but none running"
					}
					if service.DesiredCount > 2 && service.RunningCount < service.DesiredCount/2 {
						service.IsIdle = true
						service.Recommendation = "Consider reducing desired count"
					}
					if service.IsIdle {
						services = append(services, service)
					}
				}
			}
		}
	}
	return services, nil
}

// Helper functions

func extractNameFromArn(arn string) string {
	// ARN format: arn:aws:ecs:region:account:cluster/name
	parts := splitLast(arn, "/")
	if len(parts) == 2 {
		return parts[1]
	}
	return arn
}

func splitLast(s, sep string) []string {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i:i+len(sep)] == sep {
			return []string{s[:i], s[i+len(sep):]}
		}
	}
	return []string{s}
}

func estimateRDSHourlyCost(instanceClass string) float64 {
	// Simplified cost estimation (actual varies by engine and region)
	// These are rough us-east-1 on-demand prices
	costs := map[string]float64{
		"db.t3.micro":   0.017,
		"db.t3.small":   0.034,
		"db.t3.medium":  0.068,
		"db.t3.large":   0.136,
		"db.t3.xlarge":  0.272,
		"db.m5.large":   0.171,
		"db.m5.xlarge":  0.342,
		"db.m5.2xlarge": 0.684,
		"db.r5.large":   0.240,
		"db.r5.xlarge":  0.480,
		"db.r5.2xlarge": 0.960,
	}

	if cost, ok := costs[instanceClass]; ok {
		return cost
	}
	return 0.10 // Default estimate
}
