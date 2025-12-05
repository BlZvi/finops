package aws

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// NAT Gateway hourly cost (us-east-1 pricing)
const natGatewayHourlyCost = 0.045

// EBS Snapshot cost per GB per month
const snapshotCostPerGBMonth = 0.05

// Thresholds
const (
	snapshotAgeThresholdDays = 90 // Snapshots older than this are flagged
	rdsStoppedThresholdDays  = 7  // RDS stopped for more than this is flagged
	ecsIdleCPUThreshold      = 10 // CPU utilization below this is considered idle
	ecsIdleMemThreshold      = 20 // Memory utilization below this is considered idle
)

// getNATGateways finds NAT Gateways and estimates their cost.
func (p *Provider) getNATGateways(ctx context.Context, regions []string) ([]core.NATGatewayInfo, error) {
	var gateways []core.NATGatewayInfo

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		result, err := client.DescribeNatGateways(ctx, &ec2.DescribeNatGatewaysInput{})
		if err != nil {
			continue
		}

		for _, nat := range result.NatGateways {
			if nat.State != "available" {
				continue
			}

			gateway := core.NATGatewayInfo{
				ID:         aws.ToString(nat.NatGatewayId),
				Region:     region,
				State:      string(nat.State),
				VPCID:      aws.ToString(nat.VpcId),
				SubnetID:   aws.ToString(nat.SubnetId),
				HourlyCost: natGatewayHourlyCost,
				// Monthly cost = 24 * 30 * hourly = ~$32.40/month per NAT GW
				PotentialSavings: natGatewayHourlyCost * 24 * 30,
			}

			gateways = append(gateways, gateway)
		}
	}

	return gateways, nil
}

// getOldSnapshots finds EBS snapshots older than the threshold.
func (p *Provider) getOldSnapshots(ctx context.Context, regions []string, accountID string) ([]core.SnapshotInfo, error) {
	var snapshots []core.SnapshotInfo
	cutoffTime := time.Now().AddDate(0, 0, -snapshotAgeThresholdDays)

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := ec2.NewFromConfig(regionCfg)

		// Only get snapshots owned by this account
		result, err := client.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{
			OwnerIds: []string{accountID},
		})
		if err != nil {
			continue
		}

		for _, snap := range result.Snapshots {
			if snap.StartTime == nil {
				continue
			}

			// Check if older than threshold
			if snap.StartTime.After(cutoffTime) {
				continue
			}

			age := int(time.Since(*snap.StartTime).Hours() / 24)
			size := int(aws.ToInt32(snap.VolumeSize))

			snapshot := core.SnapshotInfo{
				ID:          aws.ToString(snap.SnapshotId),
				Region:      region,
				VolumeID:    aws.ToString(snap.VolumeId),
				VolumeSize:  size,
				CreatedTime: *snap.StartTime,
				Age:         age,
				Description: aws.ToString(snap.Description),
				Cost:        float64(size) * snapshotCostPerGBMonth,
			}

			snapshots = append(snapshots, snapshot)
		}
	}

	return snapshots, nil
}

// getIdleRDSInstances finds RDS instances that have been stopped for too long.
func (p *Provider) getIdleRDSInstances(ctx context.Context, regions []string) ([]core.RDSInstanceInfo, error) {
	var instances []core.RDSInstanceInfo

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		client := rds.NewFromConfig(regionCfg)

		result, err := client.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{})
		if err != nil {
			continue
		}

		for _, db := range result.DBInstances {
			status := aws.ToString(db.DBInstanceStatus)

			// Only interested in stopped instances
			if status != "stopped" {
				continue
			}

			// Check how long it's been stopped
			// Note: AWS doesn't provide "stopped since" directly, so we estimate
			// In reality, you'd query CloudTrail or track this separately
			instance := core.RDSInstanceInfo{
				ID:            aws.ToString(db.DBInstanceIdentifier),
				Engine:        aws.ToString(db.Engine),
				InstanceClass: aws.ToString(db.DBInstanceClass),
				Region:        region,
				Status:        status,
				StorageGB:     int(aws.ToInt32(db.AllocatedStorage)),
				// Estimate hourly cost based on instance class (simplified)
				HourlyCost: estimateRDSHourlyCost(aws.ToString(db.DBInstanceClass)),
			}

			// RDS is auto-started after 7 days if stopped, so any stopped instance
			// is potentially wasteful
			instance.DaysStopped = 1 // Minimum, since we found it stopped

			instances = append(instances, instance)
		}
	}

	return instances, nil
}

// getOverProvisionedECS finds ECS services with low utilization.
func (p *Provider) getOverProvisionedECS(ctx context.Context, regions []string) ([]core.ECSServiceInfo, error) {
	var services []core.ECSServiceInfo

	for _, region := range regions {
		regionCfg := p.ConfigForRegion(region)
		ecsClient := ecs.NewFromConfig(regionCfg)

		// List clusters
		clusters, err := ecsClient.ListClusters(ctx, &ecs.ListClustersInput{})
		if err != nil {
			continue
		}

		for _, clusterArn := range clusters.ClusterArns {
			// List services in cluster
			svcList, err := ecsClient.ListServices(ctx, &ecs.ListServicesInput{
				Cluster: aws.String(clusterArn),
			})
			if err != nil {
				continue
			}

			if len(svcList.ServiceArns) == 0 {
				continue
			}

			// Describe services
			svcDesc, err := ecsClient.DescribeServices(ctx, &ecs.DescribeServicesInput{
				Cluster:  aws.String(clusterArn),
				Services: svcList.ServiceArns,
			})
			if err != nil {
				continue
			}

			for _, svc := range svcDesc.Services {
				// Extract cluster name from ARN
				clusterName := extractNameFromArn(clusterArn)

				service := core.ECSServiceInfo{
					ClusterName:    clusterName,
					ServiceName:    aws.ToString(svc.ServiceName),
					Region:         region,
					DesiredCount:   int(svc.DesiredCount),
					RunningCount:   int(svc.RunningCount),
					TaskDefinition: aws.ToString(svc.TaskDefinition),
					LaunchType:     string(svc.LaunchType),
				}

				// Flag services with 0 running tasks but desired > 0
				if service.DesiredCount > 0 && service.RunningCount == 0 {
					service.IsIdle = true
					service.Recommendation = "Service has desired tasks but none running"
				}

				// Flag services that might be over-provisioned
				// (In production, you'd check CloudWatch metrics for CPU/Memory)
				if service.DesiredCount > 2 && service.RunningCount < service.DesiredCount/2 {
					service.IsIdle = true
					service.Recommendation = "Consider reducing desired count"
				}

				// Only add if there's something to report
				if service.IsIdle || service.Recommendation != "" {
					services = append(services, service)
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
