package aws

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"testing"
)

func TestInventoryIdentifiersAndBillingDimensions(t *testing.T) {
	tags := []types.Tag{
		{Key: aws.String("Name"), Value: aws.String("node")},
		{Key: aws.String("Owner"), Value: aws.String("alex")},
		{Key: aws.String("aws:eks:cluster-name"), Value: aws.String("team")},
		{Key: aws.String("private"), Value: aws.String("x")},
	}
	r := ec2Resource("123", "us-east-1", types.Instance{InstanceId: aws.String("i-ab"), Tags: tags, State: &types.InstanceState{Name: "running"}, InstanceType: "m5.large", PlatformDetails: aws.String("Linux/UNIX")})
	if r.Name != "node" || r.ID != "aws/123/us-east-1/instance/i-ab" || r.Cluster != "team" || !r.Managed || len(r.Tags) != 1 || r.Tags["Owner"] != "alex" || !r.Created.IsZero() || r.Class != "m5.large/Linux/UNIX" {
		t.Fatalf("%+v", r)
	}
	d := ebsResource("123", "us-east-1", types.Volume{VolumeId: aws.String("vol-ab"), State: "available", VolumeType: "gp3", Iops: aws.Int32(3000), Throughput: aws.Int32(125), Size: aws.Int32(128)})
	if d.State != "unattached" || d.GiB != 128 || d.Class != "gp3/3000-iops/125-MBps" || d.Hourly != nil {
		t.Fatalf("%+v", d)
	}
}
