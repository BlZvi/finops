package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestEstimateCmd(t *testing.T) {
	run := func(args ...string) (string, error) {
		cmd := estimateCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	md, err := run("--demo")
	if err != nil || !strings.Contains(md, "| Total | EUR |") || !strings.Contains(md, "| Total | USD |") || !strings.Contains(md, "| 1h | 1d | 1w | 1mo | 1y |") {
		t.Fatal(md, err)
	}
	data, err := run("--demo", "--json", "--ranges", "4h,3d,2w,3mo,1y")
	var p allocation.Projection
	if err != nil || json.Unmarshal([]byte(data), &p) != nil || len(p.Ranges) != 5 || len(p.Lines) == 0 || p.Ranges[3].Label != "3mo" || len(p.Lines[0].Costs) != 5 {
		t.Fatal(data, err)
	}
	for _, args := range [][]string{{"--demo", "--gcloud"}, {"--demo", "--ranges", "1m"}, {"--demo", "--gcp-project", "sample"}, {"--worker", "a", "--gcp-project", "sample"}, {"--gcp-project", "sample", "--ttl-key", "owner"}} {
		if _, err := run(args...); err == nil {
			t.Error(args)
		}
	}
}

func TestEstimateMarkdown(t *testing.T) {
	now := time.Now().UTC()
	ranges, _ := allocation.Horizons(now, []string{"1h", "1d"})
	r := allocation.Rate{Kind: "VM", State: "running", Group: allocation.Group{Owner: "test|team", Currency: "USD", TTL: "infinite"}, Hourly: 1, OwnerFrom: "project"}
	unknown := allocation.Rate{Kind: "Disk", State: "attached", Unpriced: true, Group: allocation.Group{Currency: "USD"}}
	p := allocation.Project(now, ranges, []allocation.Rate{r, unknown})
	keys, _ := core.Keys(nil)
	text := estimateMarkdown("Snapshot", p, true, keys, nil)
	for _, s := range []string{"test&#124;team (project)", "| Total | USD | 2 | 0 | 1 | 1.00 | 24.00 |", "| Disk | attached | USD | 1 | 0 | 1 | N/A | N/A |", "| VM running | 1 | 0 | 0 | 0 |"} {
		if !strings.Contains(text, s) {
			t.Fatal(s, text)
		}
	}
	if p.Lines[1].Costs != nil {
		t.Fatal("unpriced rows should have null costs")
	}
}
