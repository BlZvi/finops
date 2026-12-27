package aws

import (
	"context"
	"strings"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAuditGP2PreservesPeakPerformance(t *testing.T) {
	p := fakeAWS(t, func(body string) (int, string) {
		if !strings.Contains(body, "DescribeVolumes") || !strings.Contains(body, "gp2") {
			return denied(body)
		}
		return 200, `<DescribeVolumesResponse><volumeSet>
  <item><volumeId>v-1</volumeId><volumeType>gp2</volumeType><status>in-use</status><size>2000</size><availabilityZone>us-east-1a</availabilityZone><tagSet><item><key>Owner</key><value>team</value></item></tagSet></item>
  <item><volumeId>v-2</volumeId><volumeType>gp2</volumeType><status>available</status><size>100</size><availabilityZone>us-east-1a</availabilityZone></item>
  <item><volumeId>v-3</volumeId><volumeType>gp2</volumeType><status>in-use</status><size>200</size><availabilityZone>us-east-1a</availabilityZone></item>
  <item><volumeId>v-4</volumeId><volumeType>gp3</volumeType><status>in-use</status><size>100</size><availabilityZone>us-east-1a</availabilityZone></item>
  </volumeSet></DescribeVolumesResponse>`
	})
	r, err := p.RunAudit(context.Background(), "account", core.AuditOptions{CheckUnused: true, Regions: []string{"us-east-1"}})
	if err != nil || r.Failed(core.CheckGP2) || len(r.GP2Volumes) != 1 {
		t.Fatal(r, err)
	}
	v := r.GP2Volumes[0]
	if v.MonthlySaving == nil || *v.MonthlySaving != 20 || v.ID != "v-1" || v.Tags["Owner"] != "team" || !strings.Contains(v.Reason, "6000 IOPS") {
		t.Fatal(v)
	}
	if !r.Failed(core.CheckVolumes) {
		t.Fatal("unexpected success on denied unused disk call")
	}
}
