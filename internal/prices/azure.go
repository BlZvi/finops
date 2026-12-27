package prices

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var azureVM = regexp.MustCompile("^(Standard_[A-Za-z0-9_]+)/(?:Regular/)?(Windows|Linux)$")
var azureDisk = regexp.MustCompile("^(Premium|StandardSSD|Standard)_(LRS|ZRS)/([1-9][0-9]{0,4})-GiB(?:/([PES][0-9]+))?$")

// AzureDiskClass retains existing inventory keys for the default disk tier.
// Explicit performance upgrades require separate, approved rates.
func AzureDiskClass(class, tier string) string {
	if tier == "" {
		return class
	}
	if parts := azureDisk.FindStringSubmatch(class); parts != nil && strings.HasPrefix(azureMeter(parts), tier+" ") {
		return class
	}
	return class + "/" + tier
}

// Azure bills a provisioned storage tier, rounded up to the next size.
func azureMeter(parts []string) string {
	size, _ := strconv.Atoi(parts[3])
	prefix := map[string]string{"Premium": "P", "StandardSSD": "E", "Standard": "S"}[parts[1]]
	if prefix == "S" && parts[2] != "LRS" {
		return ""
	}
	for i, n := range []int{4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32767} {
		if size > n || prefix == "S" && n < 32 {
			continue
		}
		tier := prefix + []string{"1", "2", "3", "4", "6", "10", "15", "20", "30", "40", "50", "60", "70", "80"}[i]
		if parts[4] != "" && parts[4] != tier {
			return ""
		}
		return tier + " " + parts[2] + " Disk"
	}
	return ""
}

const azureURL = "https://prices.azure.com/api/retail/prices"

func (c *resolver) microsoft(ctx context.Context, k key) (float64, string, error) {
	service, field, value, os := "Virtual Machines", "armSkuName", "", ""
	if vm := azureVM.FindStringSubmatch(k.class); k.kind == "VM" && vm != nil {
		value, os = vm[1], vm[2]
	} else if disk := azureDisk.FindStringSubmatch(k.class); k.kind == "Disk" && disk != nil {
		service, field, value = "Storage", "meterName", azureMeter(disk)
	}
	if value == "" {
		return 0, "", nil
	}
	filter := fmt.Sprintf("serviceName eq '%s' and armRegionName eq '%s' and %s eq '%s' and priceType eq 'Consumption'", service, k.location, field, value)
	prices := c.azure[filter]
	if prices == nil {
		prices = catalog{}
		seen := map[string]bool{}
		for next := azureURL + "?$filter=" + url.QueryEscape(filter); next != ""; {
			base, _, _ := strings.Cut(next, "?")
			if (base != azureURL && base != "https://prices.azure.com:443/api/retail/prices") || seen[next] {
				return 0, "", fmt.Errorf("invalid Azure prices continuation")
			}
			seen[next] = true
			var page struct {
				Items []struct {
					ServiceName, Type, ArmRegionName, ArmSkuName, CurrencyCode, UnitOfMeasure, MeterName, MeterID, ProductName, SKUName string
					RetailPrice, TierMinimumUnits                                                                                       float64
					EffectiveStartDate                                                                                                  time.Time
					IsPrimaryMeterRegion                                                                                                bool
				}
				NextPageLink string
			}
			if err := c.page(ctx, next, &page); err != nil {
				return 0, "", err
			}
			if page.Items == nil {
				return 0, "", fmt.Errorf("missing Azure prices list")
			}
			for _, p := range page.Items {
				if p.ServiceName != service || p.Type != "Consumption" || p.CurrencyCode != "USD" || p.ArmRegionName != k.location || !p.IsPrimaryMeterRegion || p.TierMinimumUnits != 0 || p.MeterID == "" || p.EffectiveStartDate.After(c.now) {
					continue
				}
				source := "Azure Retail " + p.MeterID
				if service == "Storage" {
					if p.MeterName == value && p.UnitOfMeasure == "1/Month" && strings.Contains(p.ProductName, "Managed Disks") {
						prices.put("", p.RetailPrice/hours, source)
					}
					continue
				}
				name := strings.ToLower(p.ProductName + " " + p.SKUName + " " + p.MeterName)
				if p.UnitOfMeasure != "1 Hour" || p.ArmSkuName != value || !strings.HasPrefix(p.ProductName, "Virtual Machines ") || strings.Contains(name, "spot") || strings.Contains(name, "low priority") {
					continue
				}
				platform := "Linux"
				if strings.Contains(name, "windows") {
					platform = "Windows"
				}
				prices.put(platform, p.RetailPrice, source)
			}
			next = page.NextPageLink
		}
		c.azure[filter] = prices
	}
	q := prices[os]
	return q.rate, q.source, nil
}
