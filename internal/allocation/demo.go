package allocation

import (
	"math"
	"time"
)

// Demo exercises the same estimator as stored data. Never written to the DB.
func Demo(now time.Time) Report {
	r := Build(now, demoCharges(now, Window))
	r.Demo = true
	return r
}

func DemoHistory(now time.Time, p Period) History {
	h := BuildHistory(p, demoCharges(now, min(3*366, int(Midnight(now).Sub(p.Previous)/(24*time.Hour)))))
	h.Demo = true
	return h
}

func demoCharges(now time.Time, days int) []Charge {
	today := Midnight(now)
	var charges []Charge
	for index, s := range []struct {
		cloud, account, currency, owner, project, service string
		left                                              int
		daily                                             float64
	}{
		{"gcp", "sandbox-ml-01", "USD", "Maya Patel", "model-training", "Compute Engine", 2, 84.40},
		{"aws", "424200000004", "USD", "Alex Chen", "analytics-prod", "Amazon EC2", 12, 58.25},
		{"azure", "platform-dev", "USD", "Jordan Lee", "payments-staging", "Virtual Machines", 6, 47.10},
		{"gcp", "shared-tools", "USD", "Sam Rivera", "search-index", "Cloud Storage", 19, 32.95},
		{"aws", "424200000007", "USD", "Maya Patel", "notebook-lab", "Amazon SageMaker", -2, 26.65},
		{"azure", "platform-dev", "USD", "Noah Williams", "media-preview", "Blob Storage", 1, 22.14},
		{"aws", "424200000004", "USD", "Alex Chen", "event-replay", "Amazon SQS", 4, 19.65},
		{"gcp", "sandbox-ml-01", "USD", "", "data-import", "BigQuery", 0, 17.57},
		{"gcp", "shared-tools", "USD", "Jordan Lee", "build-runners", "Compute Engine", 9, 15.38},
		{"aws", "424200000007", "USD", "Sam Rivera", "catalog-qa", "Amazon ElastiCache", 3, 11.21},
		{"azure", "platform-dev", "USD", "Noah Williams", "reporting-dev", "Azure SQL", 15, 9.85},
		{"aws", "424200000007", "USD", "", "sandbox", "Amazon EC2", 99, 5.92},
		{"azure", "platform-eu", "EUR", "Sam Rivera", "mirror-test", "Blob Storage", 5, 35.20},
		{"gcp", "research-eu", "EUR", "Maya Patel", "data-extract", "BigQuery", 10, 21.65},
	} {
		ttl := today.AddDate(0, 0, s.left).Format(time.DateOnly)
		switch s.left {
		case 0:
			ttl = ""
		case 99:
			ttl = "someday"
		case 6:
			ttl = "14d"
		case 19:
			ttl = "infinite"
		}
		g := Group{s.cloud, s.account, s.currency, s.owner, s.project, ttl}
		first := today.AddDate(0, 0, -3*366)
		if ttl == "14d" {
			first = today.AddDate(0, 0, -8)
		}
		for i := 1; i <= days; i++ {
			d := today.AddDate(0, 0, -i)
			if d.Before(first) {
				break
			}
			// Deterministic sample activity shared by both dashboard views.
			t := float64(i)
			scale := 1 + 0.12*math.Sin(t*.53+float64(index)) + 0.09*math.Cos(t*.12) + 0.14*math.Cos(t/65)
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				scale *= .74
			}
			if s.project == "model-training" && i%30 >= 9 && i%30 <= 12 {
				scale *= 1.85
			}
			if s.project == "notebook-lab" && i < 3 {
				scale *= .15
			}
			charges = append(charges, Charge{Group: g, First: first, Day: d, Cost: math.Round(s.daily*scale*100) / 100, Service: s.service})
		}
	}
	return charges
}
