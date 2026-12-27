package azure

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	cm "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

type resourceDay struct {
	id, currency string
	day          time.Time
}

// A query supports two grouping columns. Anchor every observation to the
// resource, day and currency. Attach a tag only when it covers the exact
// same spend and has one value.
type resourceTags map[resourceDay]map[string]map[string]float64

func (groups resourceTags) add(page *cm.QueryProperties, canonical, key string) error {
	if len(page.Rows) == 0 {
		return nil
	}
	columns := map[string]int{}
	for i, c := range page.Columns {
		if c != nil && c.Name != nil {
			columns[strings.ToLower(*c.Name)] = i
		}
	}
	for _, name := range []string{"resourceid", "currency", "usagedate"} {
		if _, ok := columns[name]; !ok {
			return fmt.Errorf("azure allocation missing %s", name)
		}
	}
	if canonical == "service" {
		if _, ok := columns["servicename"]; !ok {
			return fmt.Errorf("azure allocation missing ServiceName")
		}
		key = "" // The second grouping is a dimension, not a tag.
	} else if _, ok := columns["tagvalue"]; !ok {
		if _, ok := columns[strings.ToLower(key)]; !ok {
			return fmt.Errorf("azure allocation missing tag value for %s", key)
		}
	}
	cost, ok := columns["cost"]
	if !ok {
		cost, ok = columns["pretaxcost"]
	}
	if !ok {
		return fmt.Errorf("azure allocation missing cost")
	}
	parsed, err := parseUsage(page.Columns, page.Rows, key)
	if err != nil {
		return err
	}
	for i, row := range page.Rows {
		if len(row) != len(page.Columns) {
			return fmt.Errorf("azure allocation: short row")
		}
		amount, ok := row[cost].(float64)
		currency, _ := row[columns["currency"]].(string)
		if !ok || math.IsNaN(amount) || math.IsInf(amount, 0) || strings.TrimSpace(currency) == "" {
			return fmt.Errorf("azure allocation: invalid amount or currency")
		}
		r := parsed[i]
		id, _ := row[columns["resourceid"]].(string)
		d := resourceDay{strings.ToLower(id), r.Currency, r.Day}
		if groups[d] == nil {
			groups[d] = map[string]map[string]float64{}
		}
		if groups[d][canonical] == nil {
			groups[d][canonical] = map[string]float64{}
		}
		value := r.Tags[key]
		if canonical == "service" {
			service, _ := row[columns["servicename"]].(string)
			value = strings.TrimSpace(service)
			if value == "" {
				value = "Unknown service"
			}
		}
		groups[d][canonical][value] += r.Cost
	}
	return nil
}

func (groups resourceTags) reconcileServices() error {
	for _, group := range groups {
		var diff float64
		for _, cost := range group["owner"] {
			diff += cost
		}
		for _, cost := range group["service"] {
			diff -= cost
		}
		if len(group["owner"]) != 0 || len(group["service"]) != 0 {
			if len(group["owner"]) == 0 || len(group["service"]) == 0 || math.Abs(diff) > 0.00001 {
				return fmt.Errorf("azure allocation: service and owner totals changed during sync, retry")
			}
		}
	}
	return nil
}

func (groups resourceTags) rows() []core.CostRow {
	var out []core.CostRow
	for d, group := range groups {
		var total float64
		for _, v := range group["owner"] {
			total += v
		}
		unambiguous := func(key string) string {
			if d.id != "" && len(group[key]) == 1 {
				for value, cost := range group[key] {
					if math.Abs(cost-total) < 0.00001 {
						return value
					}
				}
			}
			return ""
		}
		project, ttl := unambiguous("project"), unambiguous("ttl")
		services := group["service"]
		for owner, cost := range group["owner"] {
			// With exactly one owner we can use each service charge directly.
			// Otherwise never infer an owner/service pairing from equal costs.
			if len(group["owner"]) == 1 && len(services) != 0 {
				for name, amount := range services {
					r := core.AllocationRow(d.day, d.currency, amount, owner, project, ttl)
					r.Service = name
					out = append(out, r)
				}
				continue
			}
			r := core.AllocationRow(d.day, d.currency, cost, owner, project, ttl)
			if len(services) == 1 {
				for name := range services {
					r.Service = name
				}
			} else if len(services) > 1 {
				r.Service = "Unknown service"
			}
			out = append(out, r)
		}
	}
	return out
}

func (p *Provider) CollectAllocations(ctx context.Context, account string, from, to time.Time, k core.AllocationKeys) ([]core.CostRow, error) {
	groups := resourceTags{}
	for _, tag := range []struct{ name, key string }{{"owner", k.Owner}, {"project", k.Project}, {"ttl", k.TTL}} {
		err := p.usage(ctx, account, from, to, []*cm.QueryGrouping{
			{Type: toPtr(cm.QueryColumnTypeDimension), Name: toPtr("ResourceId")},
			{Type: toPtr(cm.QueryColumnTypeTagKey), Name: toPtr(tag.key)},
		}, func(page *cm.QueryProperties) error { return groups.add(page, tag.name, tag.key) })
		if err != nil {
			return nil, fmt.Errorf("azure allocation %s: %w", tag.key, err)
		}
	}
	if k.Services {
		err := p.usage(ctx, account, from, to, []*cm.QueryGrouping{
			{Type: toPtr(cm.QueryColumnTypeDimension), Name: toPtr("ResourceId")},
			{Type: toPtr(cm.QueryColumnTypeDimension), Name: toPtr("ServiceName")},
		}, func(page *cm.QueryProperties) error { return groups.add(page, "service", "") })
		if err != nil {
			return nil, fmt.Errorf("azure allocation services: %w", err)
		}
		if err := groups.reconcileServices(); err != nil {
			return nil, err
		}
	}
	return groups.rows(), nil
}
