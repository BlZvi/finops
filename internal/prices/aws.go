package prices

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

var awsVM = regexp.MustCompile("^[a-z0-9-]+[.][a-z0-9-]+/(Linux/UNIX|Windows)$")
var awsDisk = regexp.MustCompile("^(gp2|gp3|st1|sc1)(?:/([0-9]+)-iops)?(?:/([0-9]+)-MBps)?$")

func (c *resolver) amazon(ctx context.Context, k key) (float64, float64, string, error) {
	disk := awsDisk.FindStringSubmatch(k.class)
	supported := k.kind == "Disk" && disk != nil || k.kind == "VM" && awsVM.MatchString(k.class)
	if !supported {
		return 0, 0, "", nil
	}
	prices := c.aws[k.location]
	if prices == nil {
		body, err := c.get(ctx, "https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonEC2/current/"+k.location+"/index.csv")
		if err != nil {
			return 0, 0, "", err
		}
		defer func() { _ = body.Close() }()
		prices, err = readAWS(body, k.location)
		if err != nil {
			return 0, 0, "", err
		}
		c.aws[k.location] = prices
	}
	if k.kind == "VM" {
		q := prices[k.class]
		return q.rate, 0, q.source, nil
	}
	q := prices["EBS:VolumeUsage."+disk[1]]
	if q.rate == 0 {
		return 0, 0, "", nil
	}
	var extra float64
	if disk[1] == "gp3" {
		iops, _ := strconv.Atoi(disk[2])
		mbps, _ := strconv.Atoi(disk[3])
		if iops < 3000 || iops > 80000 || mbps < 125 || mbps > 2000 {
			return 0, 0, "", nil
		}
		if iops > 3000 {
			v := prices["EBS:VolumeP-IOPS.gp3"]
			if v.rate == 0 {
				return 0, 0, "", nil
			}
			extra += v.rate * float64(iops-3000)
			q.source += " + " + v.source
		}
		if mbps > 125 {
			v := prices["EBS:VolumeP-Throughput.gp3"]
			if v.rate == 0 {
				return 0, 0, "", nil
			}
			extra += v.rate * float64(mbps-125) / 1024
			q.source += " + " + v.source
		}
	} else if disk[3] != "" {
		return 0, 0, "", nil
	}
	return extra / hours, q.rate / hours, q.source, nil
}

// Stream the large regional CSV. Header order varies across catalog versions.
func readAWS(body io.Reader, region string) (catalog, error) {
	r := csv.NewReader(body)
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	for range 5 {
		if _, err := r.Read(); err != nil {
			return nil, err
		}
	}
	header, err := r.Read()
	if err != nil {
		return nil, err
	}
	r.FieldsPerRecord = len(header)
	cols := map[string]int{}
	for i, key := range header {
		cols[strings.ToLower(key)] = i
	}
	if _, ok := cols["region code"]; !ok {
		return nil, fmt.Errorf("invalid AmazonEC2 CSV header")
	}
	prices := catalog{}
	for {
		row, err := r.Read()
		if err == io.EOF {
			return prices, nil
		}
		if err != nil {
			return nil, err
		}
		field := func(k string) string {
			if i, ok := cols[k]; ok {
				return row[i]
			}
			return ""
		}
		if field("termtype") != "OnDemand" || field("region code") != region || field("currency") != "USD" || field("startingrange") != "0" || field("endingrange") != "Inf" || field("sku") == "" {
			continue
		}
		var id string
		if field("product family") == "Compute Instance" && field("unit") == "Hrs" && field("tenancy") == "Shared" && field("capacitystatus") == "Used" && field("pre installed s/w") == "NA" {
			switch field("operating system") + "/" + field("operation") {
			case "Linux/RunInstances":
				id = field("instance type") + "/Linux/UNIX"
			case "Windows/RunInstances:0002":
				id = field("instance type") + "/Windows"
			}
		} else {
			usage := field("usagetype")
			if i := strings.Index(usage, "-EBS:"); i >= 0 {
				usage = usage[i+1:]
			}
			switch usage + "/" + field("unit") {
			case "EBS:VolumeUsage.gp2/GB-Mo", "EBS:VolumeUsage.gp3/GB-Mo", "EBS:VolumeUsage.sc1/GB-Mo", "EBS:VolumeUsage.st1/GB-Mo", "EBS:VolumeP-IOPS.gp3/IOPS-Mo", "EBS:VolumeP-Throughput.gp3/GiBps-mo":
				id = usage
			}
		}
		if id != "" {
			rate, _ := strconv.ParseFloat(field("priceperunit"), 64)
			prices.put(id, rate, "AWS EC2 "+field("sku"))
		}
	}
}
