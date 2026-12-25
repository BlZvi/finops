package core

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AllocationUsage identifies a single, non-overlapping set of charges. These
// are base rows, never the additive tag:* breakdowns used by legacy reports.
const AllocationUsage = "allocation"

type AllocationKeys struct{ Owner, Project, TTL string }

func Keys(params map[string]string) (AllocationKeys, error) {
	get := func(name string) string {
		if s := strings.TrimSpace(params[name+"_key"]); s != "" {
			return s
		}
		return name
	}
	k := AllocationKeys{get("owner"), get("project"), get("ttl")}
	if strings.EqualFold(k.Owner, k.Project) || strings.EqualFold(k.Project, k.TTL) || strings.EqualFold(k.Owner, k.TTL) {
		return k, fmt.Errorf("owner_key, project_key and ttl_key must be distinct")
	}
	return k, nil
}

type AllocationCollector interface {
	CollectAllocations(context.Context, string, time.Time, time.Time, AllocationKeys) ([]CostRow, error)
}

func AllocationRow(day time.Time, currency string, cost float64, owner, project, ttl string) CostRow {
	return CostRow{Day: day, Currency: currency, Cost: cost, UsageType: AllocationUsage, Service: "All services",
		Tags: map[string]string{"owner": strings.TrimSpace(owner), "project": strings.TrimSpace(project), "ttl": strings.TrimSpace(ttl)}}
}
