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
// resource and day, and take charges only from the owner pass. Attach a
// dimension only when it covers the exact same spend and has one value.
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
	if _, ok := columns["tagvalue"]; !ok {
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
		if _, ok := row[cost].(float64); !ok || row[columns["currency"]] == nil || row[columns["currency"]] == "" {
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
		groups[d][canonical][r.Tags[key]] += r.Cost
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
		for owner, cost := range group["owner"] {
			out = append(out, core.AllocationRow(d.day, d.currency, cost, owner, unambiguous("project"), unambiguous("ttl")))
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
	return groups.rows(), nil
}
