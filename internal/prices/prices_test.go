package prices

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

type transport func(*http.Request) string

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(req)))}, nil
}

func snapshot(resources ...fleet.Resource) fleet.Snapshot {
	for i := range resources {
		resources[i].Account = "private"
		resources[i].ID = fmt.Sprintf("resource-%d", i)
		resources[i].State = "running"
	}
	return fleet.Snapshot{Source: "test", AsOf: time.Now(), Resources: resources}
}

const awsCSV = `metadata
metadata
metadata
metadata
metadata
SKU,Region Code,TermType,Currency,StartingRange,EndingRange,PricePerUnit,Product Family,Unit,Tenancy,CapacityStatus,Pre Installed S/W,Operating System,Operation,Instance Type,usageType
vm,us-east-1,OnDemand,USD,0,Inf,0.096,Compute Instance,Hrs,Shared,Used,NA,Linux,RunInstances,m5.large,BoxUsage:m5.large
other,us-west-1,OnDemand,USD,0,Inf,0.10,Compute Instance,Hrs,Shared,Used,NA,Linux,RunInstances,m5.large,BoxUsage:m5.large
spot,us-east-1,Reserved,USD,0,Inf,0.03,Compute Instance,Hrs,Shared,Used,NA,Linux,RunInstances,m5.large,BoxUsage:m5.large
windows,us-east-1,OnDemand,USD,0,Inf,0.19,Compute Instance,Hrs,Shared,Used,NA,Windows,RunInstances:0002,m5.large,BoxUsage:m5.large
disk,us-east-1,OnDemand,USD,0,Inf,0.08,Storage,GB-Mo,,,,,,,EBS:VolumeUsage.gp3
iops,us-east-1,OnDemand,USD,0,Inf,0.005,IOPS,IOPS-Mo,,,,,,,EBS:VolumeP-IOPS.gp3
mbps,us-east-1,OnDemand,USD,0,Inf,40.96,Throughput,GiBps-mo,,,,,,,EBS:VolumeP-Throughput.gp3
`

func TestCatalogRefresh(t *testing.T) {
	s := snapshot(fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "VM", Class: "m5.large/Linux/UNIX"})
	var c Cache
	calls := 0
	fail := false
	opts := Options{Transport: transport(func(*http.Request) string {
		calls++
		if fail {
			return "bad catalog"
		}
		return awsCSV
	})}
	check := func(expected int, price float64) {
		t.Helper()
		rates, missing, err := c.Rates(context.Background(), s, opts)
		if err != nil || len(missing) > 0 || len(rates) != 1 || *rates[0].Hourly != price || calls != expected {
			t.Fatal(rates, missing, err, calls)
		}
	}
	check(1, .096)
	s.AsOf = s.AsOf.Add(6 * time.Hour)
	check(1, .096)
	s.Resources[0].Class = "m5.large/Windows"
	check(2, .19)
	s.AsOf = s.AsOf.Add(24 * time.Hour)
	fail = true
	if rates, _, err := c.Rates(context.Background(), s, opts); err == nil || len(rates) > 0 {
		t.Error("stale catalog silently used")
	}
	fail = false
	check(4, .19)
}

func TestAWSRates(t *testing.T) {
	s := snapshot(
		fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "Disk", Class: "gp3/4000-iops/250-MBps", GiB: 100},
		fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "VM", Class: "m5.large/Linux/UNIX"},
		fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "VM", Class: "m5.large/Windows"},
		fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "VM", Class: "m5.large/spot/Linux/UNIX"},
		fleet.Resource{Cloud: "aws", Location: "us-east-1", Kind: "VM", Class: "m5.large/Linux/UNIX"},
	)
	n := 0
	rates, missing, err := Generate(context.Background(), s, Options{DiscountPct: 10, Transport: transport(func(r *http.Request) string {
		n++
		if r.URL.Host != "pricing.us-east-1.amazonaws.com" || !strings.HasSuffix(r.URL.Path, "/us-east-1/index.csv") {
			t.Fatal(r.URL)
		}
		return awsCSV
	})})
	if err != nil || n != 1 || len(missing) != 1 || len(rates) != 3 {
		t.Fatal(err, n, missing, rates)
	}
	if err := s.Prepare(rates); err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{18.0 / 730, 0.096, 0.19} {
		if got := s.Resources[i].Hourly; got == nil || math.Abs(*got-want*0.9) > 1e-10 {
			t.Errorf("%d: %+v", i, s.Resources[i])
		}
	}
	if s.Resources[3].Hourly != nil {
		t.Fatal("spot was priced")
	}
}

func TestAzurePrices(t *testing.T) {
	s := snapshot(
		fleet.Resource{Cloud: "azure", Location: "eastus", Kind: "VM", Class: "Standard_D2s_v5/Regular/Linux"},
		fleet.Resource{Cloud: "azure", Location: "eastus", Kind: "VM", Class: "Standard_D2s_v5/Windows"},
		fleet.Resource{Cloud: "azure", Location: "eastus", Kind: "Disk", Class: "Premium_LRS/100-GiB", GiB: 100},
	)
	calls := 0
	opts := Options{Transport: transport(func(r *http.Request) string {
		calls++
		if r.URL.Host != "prices.azure.com" {
			t.Fatal(r.URL)
		}
		if strings.Contains(r.URL.Query().Get("$filter"), "P10 LRS Disk") {
			return `{"Items":[{"meterId":"p10","armRegionName":"eastus","serviceName":"Storage","meterName":"P10 LRS Disk","productName":"Premium SSD Managed Disks","currencyCode":"USD","unitOfMeasure":"1/Month","type":"Consumption","isPrimaryMeterRegion":true,"retailPrice":15}]}`
		}
		if r.URL.Query().Get("page") == "2" {
			return `{"Items":[{"meterId":"lin","armRegionName":"eastus","armSkuName":"Standard_D2s_v5","serviceName":"Virtual Machines","productName":"Virtual Machines Dsv5 Series","currencyCode":"USD","unitOfMeasure":"1 Hour","type":"Consumption","isPrimaryMeterRegion":true,"retailPrice":0.1}]}`
		}
		return `{"Items":[{"meterId":"win","armRegionName":"eastus","armSkuName":"Standard_D2s_v5","serviceName":"Virtual Machines","productName":"Virtual Machines Dsv5 Series Windows","currencyCode":"USD","unitOfMeasure":"1 Hour","type":"Consumption","isPrimaryMeterRegion":true,"retailPrice":0.2},{"meterId":"spot","armRegionName":"eastus","armSkuName":"Standard_D2s_v5","serviceName":"Virtual Machines","productName":"Virtual Machines Dsv5 Series","skuName":"D2s Spot","currencyCode":"USD","unitOfMeasure":"1 Hour","type":"Consumption","isPrimaryMeterRegion":true,"retailPrice":0.01}],"NextPageLink":"https://prices.azure.com/api/retail/prices?page=2"}`
	})}
	rates, missing, err := Generate(context.Background(), s, opts)
	if err != nil || calls != 3 || len(missing) != 0 || len(rates) != 3 {
		t.Fatal(err, calls, missing, rates)
	}
	if err := s.Prepare(rates); err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{0.1, 0.2, 15.0 / 730} {
		if got := s.Resources[i].Hourly; got == nil || *got != want {
			t.Fatal(i, s.Resources[i])
		}
	}
	opts.Transport = transport(func(r *http.Request) string { return `{"Items":[],"NextPageLink":"https://invalid.example/"}` })
	if rates, _, err := Generate(context.Background(), s, opts); err == nil || len(rates) != 0 {
		t.Fatal("accepted continuation outside the pricing API")
	}
}

func TestGCPRates(t *testing.T) {
	s := snapshot(
		fleet.Resource{Cloud: "gcp", Location: "europe-west1-b", Kind: "VM", Class: "e2-standard-4"},
		fleet.Resource{Cloud: "gcp", Location: "europe-west1-c", Kind: "Disk", Class: "pd-balanced", GiB: 50},
		fleet.Resource{Cloud: "gcp", Location: "europe-west1", Kind: "Disk", Class: "pd-balanced", GiB: 50},
		fleet.Resource{Cloud: "gcp", Location: "europe-west1-c", Kind: "VM", Class: "e2-standard-4/non-standard"},
	)
	sku := func(desc, family, unit string, n int) string {
		return fmt.Sprintf(`{"skuId":"test","serviceRegions":["europe-west1"],"description":%q,"category":{"usageType":"OnDemand","resourceFamily":%q},"pricingInfo":[{"pricingExpression":{"usageUnit":%q,"tieredRates":[{"startUsageAmount":0,"unitPrice":{"currencyCode":"USD","units":"0","nanos":%d}}]}}]}`, desc, family, unit, n)
	}
	opts := Options{GoogleAPIKey: "key", Transport: transport(func(r *http.Request) string {
		if r.URL.Host != "cloudbilling.googleapis.com" || r.Header.Get("X-Goog-Api-Key") != "key" || strings.Contains(r.URL.String(), "key") {
			t.Fatal(r.URL)
		}
		if r.URL.Query().Get("pageToken") == "2" {
			return `{"skus":[` + sku("E2 Instance Ram running in EMEA", "Compute", "GiBy.h", 3000000) + "," + sku("Balanced PD Capacity", "Storage", "GiBy.mo", 100000000) + "]}"
		}
		return `{"skus":[` + sku("E2 Instance Core running in EMEA", "Compute", "h", 20000000) + `],"nextPageToken":"2"}`
	})}
	rates, missing, err := Generate(context.Background(), s, opts)
	if err != nil || len(rates) != 2 || len(missing) != 2 {
		t.Fatal(err, rates, missing)
	}
	if err := s.Prepare(rates); err != nil {
		t.Fatal(err)
	}
	if *s.Resources[0].Hourly != 0.128 || math.Abs(*s.Resources[1].Hourly-5.0/730) > 1e-9 {
		t.Fatal(rates)
	}
	opts.GoogleAPIKey = ""
	if _, _, err := Generate(context.Background(), s, opts); err == nil {
		t.Fatal("missing key accepted")
	}
}

func TestUncertainRates(t *testing.T) {
	if AzureDiskClass("Premium_LRS/100-GiB", "P10") != "Premium_LRS/100-GiB" || AzureDiskClass("Premium_LRS/100-GiB", "P20") != "Premium_LRS/100-GiB/P20" {
		t.Fatal("incorrect Azure tier keys")
	}
	c := catalog{}
	c.put("k", 1, "id1")
	c.put("k", 2, "id2")
	c.put("k", 1, "id1")
	if c["k"].rate != 0 {
		t.Fatal("selected a conflicting rate")
	}
	for _, d := range []float64{-0.5, 101, math.NaN()} {
		if _, _, err := Generate(context.Background(), snapshot(), Options{DiscountPct: d}); err == nil {
			t.Fatal("invalid discount", d)
		}
	}
}
