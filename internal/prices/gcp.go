package prices

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var gcpZone = regexp.MustCompile("^([a-z]+-[a-z]+[0-9]+)-[a-z]$")
var gcpVM = regexp.MustCompile("^(e2|n2)-standard-(2|4|8|16|32|48|64|80|96|128)$")
var diskSKUs = map[string]string{"pd-standard": "Storage PD Capacity", "pd-balanced": "Balanced PD Capacity", "pd-ssd": "SSD backed PD Capacity"}

func (c *resolver) google(ctx context.Context, k key) (float64, float64, string, error) {
	zone := gcpZone.FindStringSubmatch(k.location)
	vm := gcpVM.FindStringSubmatch(k.class)
	supported := k.kind == "VM" && vm != nil || k.kind == "Disk" && diskSKUs[k.class] != ""
	if zone == nil || !supported {
		return 0, 0, "", nil
	}
	if c.gcp == nil {
		if err := c.loadGoogle(ctx); err != nil {
			return 0, 0, "", err
		}
	}
	region := zone[1] + "/"
	if k.kind == "Disk" {
		q := c.gcp[region+diskSKUs[k.class]]
		return 0, q.rate / hours, q.source, nil
	}
	cores, _ := strconv.Atoi(vm[2])
	if vm[1] == "e2" && cores > 32 {
		return 0, 0, "", nil
	}
	series := region + strings.ToUpper(vm[1]) + " Instance "
	cpu, mem := c.gcp[series+"Core"], c.gcp[series+"Ram"]
	if cpu.rate == 0 || mem.rate == 0 {
		return 0, 0, "", nil
	}
	return float64(cores) * (cpu.rate + 4*mem.rate), 0, cpu.source + " + " + mem.source + " (CPU and RAM only)", nil
}

type googleSKU struct {
	SkuID, Description string
	Category           struct{ UsageType, ResourceFamily string }
	ServiceRegions     []string
	PricingInfo        []struct {
		PricingExpression struct {
			UsageUnit   string
			TieredRates []struct {
				StartUsageAmount float64
				UnitPrice        struct {
					CurrencyCode, Units string
					Nanos               int64
				}
			}
		}
	}
}

func (c *resolver) loadGoogle(ctx context.Context) error {
	c.gcp = catalog{}
	seen := map[string]bool{}
	for token := ""; ; {
		if seen[token] {
			return fmt.Errorf("repeated Google catalog page")
		}
		seen[token] = true
		var page struct {
			Skus          []googleSKU
			NextPageToken string
		}
		endpoint := "https://cloudbilling.googleapis.com/v1/services/6F81-5844-456A/skus?currencyCode=USD&pageSize=5000&pageToken=" + url.QueryEscape(token)
		if err := c.page(ctx, endpoint, &page); err != nil {
			return err
		}
		if page.Skus == nil {
			return fmt.Errorf("missing Google SKU list")
		}
		for _, s := range page.Skus {
			if s.Category.UsageType != "OnDemand" || s.SkuID == "" || len(s.PricingInfo) != 1 {
				continue
			}
			exp := s.PricingInfo[0].PricingExpression
			if len(exp.TieredRates) != 1 || exp.TieredRates[0].StartUsageAmount != 0 {
				continue
			}
			p := exp.TieredRates[0].UnitPrice
			units, err := strconv.ParseInt(p.Units, 10, 64)
			if p.CurrencyCode != "USD" || err != nil || units < 0 || p.Nanos < 0 || p.Nanos >= 1e9 {
				continue
			}
			name, _, _ := strings.Cut(s.Description, " in ")
			name = strings.TrimSuffix(name, " running")
			switch name + "/" + s.Category.ResourceFamily + "/" + exp.UsageUnit {
			case "E2 Instance Core/Compute/h", "N2 Instance Core/Compute/h",
				"E2 Instance Ram/Compute/GiBy.h", "N2 Instance Ram/Compute/GiBy.h",
				"Storage PD Capacity/Storage/GiBy.mo", "Balanced PD Capacity/Storage/GiBy.mo", "SSD backed PD Capacity/Storage/GiBy.mo":
				for _, region := range s.ServiceRegions {
					c.gcp.put(region+"/"+name, float64(units)+float64(p.Nanos)/1e9, "GCP Compute "+s.SkuID)
				}
			}
		}
		token = page.NextPageToken
		if token == "" {
			return nil
		}
	}
}
