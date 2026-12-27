package azure

import (
	"context"
	"strings"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAuditUnusedAzure(t *testing.T) {
	p := fakeAzure(func(url, body string) (int, string) {
		switch {
		case strings.Contains(url, "/disks?"):
			return 200, `{"value":[
   {"id":"/subscriptions/sub/d","name":"disk","location":"westus","tags":{"Owner":"alex"},"sku":{"name":"Premium_LRS"},"properties":{"diskState":"Unattached","diskSizeGB":128}},
   {"managedBy":"vm","properties":{"diskState":"Unattached"}},
   {"managedByExtended":["vm"],"properties":{"diskState":"Unattached"}},
   {"properties":{"diskState":"ActiveSAS"}}
   ]}`
		case strings.Contains(url, "?page=2"):
			return 200, `{"value":[{"id":"/subscriptions/sub/ip","location":"westus","name":"reserved","properties":{"publicIPAllocationMethod":"Static","publicIPAddressVersion":"IPv4","ipAddress":"192.0.2.1","provisioningState":"Succeeded"}}]}`
		default:
			return 200, `{"nextLink":"https://management.azure.com/subscriptions/sub/providers/Microsoft.Network/publicIPAddresses?page=2","value":[
   {"properties":{"publicIPAllocationMethod":"Static","publicIPAddressVersion":"IPv4","ipAddress":"192.0.2.2","provisioningState":"Succeeded","natGateway":{"id":"nat"}}},
   {"properties":{"publicIPAllocationMethod":"Static","publicIPAddressVersion":"IPv4","ipAddress":"192.0.2.3","provisioningState":"Succeeded","ipConfiguration":{}}}
   ]}`
		}
	})
	r, err := p.RunAudit(context.Background(), "sub", core.AuditOptions{CheckUnused: true})
	if err != nil || len(r.Errors) != 0 || len(r.UnusedVolumes) != 1 || len(r.UnusedIPs) != 1 || r.UnusedVolumes[0].Tags["Owner"] != "alex" || r.UnusedIPs[0].Name != "reserved" {
		t.Fatal(r, err)
	}
	items, err := p.UnusedIPs(context.Background())
	if err != nil || len(items) != 1 || items[0].ID != "/subscriptions/sub/ip" || items[0].Hourly != nil {
		t.Fatal(items, err)
	}
}

func TestInventoryIncompleteAzure(t *testing.T) {
	for _, response := range []string{`{}`, `{"value":[null]}`, `{"value":[{"id":"/subscriptions/other/d","name":"disk","location":"westus"}]}`} {
		p := fakeAzure(func(url, body string) (int, string) {
			if strings.Contains(url, "/disks?") {
				return 200, response
			}
			return 200, `{"value":[{"id":"/subscriptions/sub/vm","name":"one","location":"westus"}]}`
		})
		if resources, err := p.Inventory(context.Background()); err == nil || len(resources) != 0 {
			t.Fatal(response, resources, err)
		}
	}
	p := fakeAzure(func(url, body string) (int, string) {
		if strings.Contains(url, "/disks?") {
			return 200, `{"value":[{"id":"/subscriptions/sub/d","name":"disk","location":"westus","managedBy":"vm","properties":{"diskState":"Unattached"}}]}`
		}
		return 200, `{"value":[]}`
	})
	if resources, err := p.Inventory(context.Background()); err != nil || len(resources) != 1 || resources[0].State != "unknown" {
		t.Fatal(resources, err)
	}
}

func TestAuditAzureDenial(t *testing.T) {
	p := fakeAzure(func(url, body string) (int, string) { return 403, `{"error":{"code":"Denied","message":"no"}}` })
	r, err := p.RunAudit(context.Background(), "sub", core.AuditOptions{CheckUnused: true})
	if err != nil || !r.Failed(core.CheckIPs) || !r.Failed(core.CheckVolumes) {
		t.Fatal(r, err)
	}
}
