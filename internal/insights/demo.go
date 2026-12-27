package insights

import (
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Demo supplies a consistent timeline only when the operator chooses
// built-in sample inventory. Never synthesize observations for real data.
func Demo(now time.Time) ([]fleet.Snapshot, Usage, []Remediation) {
	now = now.UTC().Truncate(time.Second)
	var history []fleet.Snapshot
	for i := 31; i >= 0; i-- {
		s := fleet.Demo(now.AddDate(0, 0, -i))
		// Keep resource creation times stable across samples.
		for j := range s.Resources {
			s.Resources[j].Created = now.AddDate(0, 0, -45)
		}
		if i > 0 {
			s.Resources[2].Hourly = fleet.USD(.35)
			s.Resources[2].Class = "m5.xlarge"
			s.Resources[9].State = "attached"
			s.Resources[7].Tags["team"] = "sandbox"
			if i > 5 {
				s.Resources[4].Hourly = fleet.USD(.08)
			}
			old := s.Resources[5]
			old.ID += "-old"
			old.Name += "-old"
			old.Hourly = fleet.USD(.12)
			s.Resources = append(s.Resources, old)
			if i > 1 && (s.AsOf.Weekday() == time.Saturday || s.AsOf.Weekday() == time.Sunday) {
				for _, j := range []int{2, 6, 10} {
					s.Resources[j].State = "stopped"
				}
			}
		}
		// Short lived builds have only appeared recently.
		for j := 8; j >= 0; j -= 4 {
			if i > 2 || i > 0 && j == 8 {
				s.Resources = append(s.Resources[:j], s.Resources[j+1:]...)
				continue
			}
			s.Resources[j].Created = now.Add(-48 * time.Hour)
		}
		for _, item := range []fleet.Resource{
			{Name: "legacy-data", Account: "424200000004", Cloud: "aws", Location: "us-east-1", Kind: "Disk", Class: "gp2", GiB: 2000, State: "attached", Hourly: fleet.USD(200. / 730)},
			{Name: "checkout-db", Account: "platform-dev", Cloud: "azure", Location: "eastus", Kind: "Database", Class: "demo-db-4", State: "running", Hourly: fleet.USD(.44)},
			{Name: "lab-ip", Account: "sandbox-ml-01", Cloud: "gcp", Location: "us-central1", Kind: "IP", Class: "external-ip", State: "unattached", Hourly: fleet.USD(.01)},
		} {
			item.ID = item.Cloud + "/" + item.Account + "/" + item.Name
			item.Created = now.AddDate(0, 0, -45)
			item.PriceSource = "Example rate"
			item.Tags = map[string]string{"owner": "platform", "project": "checkout", "team": "platform", "env": "sqa", "ttl": "60d"}
			s.Resources = append(s.Resources, item)
		}
		_ = s.Prepare(nil)
		history = append(history, s)
	}
	u := Usage{}
	for i, r := range history[len(history)-1].Resources {
		if i%4 == 0 || r.Kind == "IP" {
			continue
		}
		for h := 1; h <= 30*24; h++ {
			t := now.Truncate(time.Hour).Add(-time.Duration(h) * time.Hour)
			if r.Kind == "Disk" {
				u.Samples = append(u.Samples, Sample{r.ID, t, "filesystem", fleet.USD(float64(66+i*3) - float64(h)*.04)})
				continue
			}
			cpu, memory := float64(15+i*4+h%10), float64(30+i*3+h%6)
			if i == 2 || r.Kind == "Database" {
				cpu = 10
				memory = 22
			}
			if i == 6 {
				cpu = 2
				memory = 11
			}
			u.Samples = append(u.Samples, Sample{r.ID, t, "cpu", &cpu}, Sample{r.ID, t, "memory", &memory})
		}
		if i == 2 {
			u.Alternatives = append(u.Alternatives, Alternative{ID: r.ID, From: r.Class, Class: "Half capacity (example)", Hourly: fleet.USD(.11), CPU: .5, Memory: .5})
		}
		if r.Kind == "Database" {
			u.Alternatives = append(u.Alternatives, Alternative{ID: r.ID, From: r.Class, Class: "demo-db-2", Hourly: fleet.USD(.22), CPU: .5, Memory: .5})
		}
	}
	ledger := []Remediation{{Name: "Demo worker resize", Cloud: "aws", Account: "424200000004", Currency: "USD", Owner: "Alex Chen", Service: "Amazon EC2", Day: now.AddDate(0, 0, -10).Format(time.DateOnly), Expected: 46}}
	return history, u, ledger
}
