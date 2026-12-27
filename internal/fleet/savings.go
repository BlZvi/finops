package fleet

import (
	"fmt"
	"math"
)

// GP3Review models matching the gp2 peak including bursts. Use the same
// assumptions for the inventory preview and the provider audit.
// https://docs.aws.amazon.com/prescriptive-guidance/latest/optimize-costs-microsoft-workloads/ebs-migrate-gp2-gp3.html
func GP3Review(size int, standardUSEast1 bool) (string, *float64) {
	if size <= 0 {
		return "", nil
	}
	iops, mbps := max(3000, min(16000, 3*size)), 128
	if size > 170 {
		mbps = 250
	}
	reason := fmt.Sprintf("Review gp2 to gp3 for %d GiB at %d IOPS and %d MiB/s. Check workload peaks and instance limits", size, iops, mbps)
	if !standardUSEast1 {
		return reason + ". Verify regional pricing", nil
	}
	delta := float64(size)*(.10-.08) - float64(iops-3000)*.005 - float64(mbps-125)*.04
	delta = math.Round(delta*100) / 100
	if delta <= 0 {
		return "", nil
	}
	return reason + ". Estimated us-east-1 list price difference", &delta
}
