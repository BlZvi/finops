package fleet

import (
	"fmt"
	"math"
	"time"
)

// Fractions are shares of the host's allocatable capacity. Use measured
// usage or resource requests consistently within each snapshot.
type Pod struct {
	Cloud     string   `json:"cloud"`
	Account   string   `json:"account"`
	Cluster   string   `json:"cluster"`
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	State     string   `json:"state"`
	NodeID    string   `json:"nodeId,omitempty"`
	CPU       *float64 `json:"cpuShare,omitempty"`
	Memory    *float64 `json:"memoryShare,omitempty"`
}

func validatePods(s *Snapshot) error {
	nodes := map[string]Resource{}
	for _, r := range s.Resources {
		if r.Kind == "VM" && r.Cluster != "" {
			nodes[r.ID] = r
		}
	}
	sums := map[string][2]float64{}
	seen := map[[5]string]bool{}
	for _, p := range s.Pods {
		key := [5]string{p.Cloud, p.Account, p.Cluster, p.Namespace, p.Name}
		if seen[key] || p.Name == "" || p.Namespace == "" || p.Cluster == "" || p.Account == "" || p.Cloud == "" {
			return fmt.Errorf("invalid or duplicate pod %s", p.Name)
		}
		seen[key] = true
		if p.CPU == nil && p.Memory == nil {
			continue
		}
		node, ok := nodes[p.NodeID]
		if !ok || p.Cluster != node.Cluster || p.Cloud != node.Cloud || p.Account != node.Account || p.CPU == nil || p.Memory == nil || *p.CPU < 0 || *p.Memory < 0 {
			return fmt.Errorf("invalid pod allocation on %s", p.Name)
		}
		prev := sums[p.NodeID]
		prev[0] += *p.CPU
		prev[1] += *p.Memory
		if math.Max(prev[0], prev[1]) > 1.0000001 {
			return fmt.Errorf("pod allocation exceeds capacity on %s", p.NodeID)
		}
		sums[p.NodeID] = prev
	}
	return nil
}

type PodCost struct {
	Pod
	Allocated *float64 `json:"allocatedUSD"`
}
type Kubernetes struct {
	AsOf        *time.Time `json:"asOf"`
	Pods        []PodCost  `json:"pods"`
	NodeCost    float64    `json:"nodeUSD"`
	Allocated   float64    `json:"allocatedUSD"`
	Unallocated float64    `json:"unallocatedUSD"`
	Unpriced    int        `json:"unpricedNodes"`
}

func (s Snapshot) Kubernetes(rows []Row, filters map[string]string) Kubernetes {
	k := Kubernetes{AsOf: s.PodAsOf, Pods: []PodCost{}}
	nodes := map[string]*float64{}
	for _, r := range rows {
		if r.Kind != "VM" || r.Cluster == "" {
			continue
		}
		nodes[r.ID] = r.Run
		if r.Run == nil {
			k.Unpriced++
		} else {
			k.NodeCost += *r.Run
		}
	}
	requireNode := false
	for key, val := range filters {
		if key != "account" && key != "cloud" && (val != "" || key == "owner") {
			requireNode = true
		}
	}
	for _, p := range s.Pods {
		if v := filters["account"]; v != "" && p.Account != v {
			continue
		}
		if v := filters["cloud"]; v != "" && p.Cloud != v {
			continue
		}
		cost, matched := nodes[p.NodeID]
		if !matched && (p.NodeID != "" || requireNode) {
			continue
		}
		item := PodCost{Pod: p}
		if cost != nil && p.CPU != nil && p.Memory != nil {
			item.Allocated = USD(*cost * (*p.CPU + *p.Memory) / 2)
			k.Allocated += *item.Allocated
		}
		k.Pods = append(k.Pods, item)
	}
	k.Unallocated = math.Max(0, k.NodeCost-k.Allocated)
	return k
}

func Demo(now time.Time) Snapshot {
	now = now.UTC().Truncate(time.Second)
	s := Snapshot{AsOf: now, Source: "Illustrative multi-cloud inventory", Demo: true, PodAsOf: &now}
	for i, c := range []string{"aws", "azure", "gcp"} {
		account := []string{"424200000004", "platform-dev", "sandbox-ml-01"}[i]
		location := []string{"us-east-1", "eastus", "us-central1-a"}[i]
		add := func(name, kind, state, class string, hourly float64, tags map[string]string) *Resource {
			s.Resources = append(s.Resources, Resource{ID: c + "/" + account + "/" + name, Name: name, Cloud: c, Account: account, Location: location, State: state, Class: class, Kind: kind, Hourly: USD(hourly), PriceSource: "Example rate", Created: now.Add(-48 * time.Hour), Tags: tags, Defaults: map[string]string{"owner": "platform"}})
			return &s.Resources[len(s.Resources)-1]
		}
		class := []string{"m5.large", "Standard_D2s_v5", "e2-standard-2"}[i]
		add("build-"+c, "VM", "running", class, .12+float64(i)*.02, map[string]string{"Owner": "Alex Chen", "env": "dev", "ttl": []string{"24h", "3d", "5d"}[i], "project": "build", "on_expiry": "stop", "protected": "false", "team": "platform", "cost_center": "example"})
		s.Resources[len(s.Resources)-1].Tags["pipeline"] = "checkout"
		s.Resources[len(s.Resources)-1].Tags["build_id"] = "842"
		add("cache-"+c, "Disk", "unattached", "standard", .03, map[string]string{"env": "test", "protected": "false"}).GiB = 128
		add("worker-"+c, "VM", "running", class, .21, map[string]string{"created-by": "Maya Patel", "ttl": "infinite", "schedule": "business-hours", "project": "analytics", "environment": "sqa"})
		node := add("node-"+c, "VM", "running", class, .37, map[string]string{"team": "platform", "protected": "true"})
		node.Cluster = c + "-demo"
		s.Pods = append(s.Pods, Pod{Cloud: c, Account: account, Cluster: node.Cluster, NodeID: node.ID, Namespace: "dev", Name: "build-agent", State: "Running", CPU: USD(.4), Memory: USD(.2)})
	}
	return s
}
