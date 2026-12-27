package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// Input values are percentages, one maximum per resource, metric and UTC hour.
type Sample struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Metric string    `json:"metric"`
	Value  *float64  `json:"value"`
}
type Alternative struct {
	ID     string   `json:"id"`
	From   string   `json:"fromClass"`
	Class  string   `json:"class"`
	Hourly *float64 `json:"hourlyUSD"`
	CPU    float64  `json:"cpuRatio"`
	Memory float64  `json:"memoryRatio"`
}
type Usage struct {
	Samples      []Sample      `json:"samples"`
	Alternatives []Alternative `json:"alternatives,omitempty"`
}

func (u Usage) Validate() error {
	for i, x := range u.Samples {
		if x.ID == "" || x.At.IsZero() || !slices.Contains([]string{"cpu", "memory", "filesystem"}, x.Metric) || x.Value == nil || *x.Value < 0 || *x.Value > 100 || math.IsNaN(*x.Value) {
			return fmt.Errorf("invalid usage sample %d", i)
		}
	}
	for _, a := range u.Alternatives {
		if a.ID == "" || a.Class == "" || a.From == "" || a.From == a.Class || a.Hourly == nil || *a.Hourly <= 0 || a.CPU <= 0 || a.Memory <= 0 {
			return fmt.Errorf("invalid rightsizing candidate for %s", a.ID)
		}
	}
	return nil
}

type Utilization struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Account  string   `json:"account"`
	Class    string   `json:"class"`
	Hours    int      `json:"hours"`
	CPU      *float64 `json:"cpuP95"`
	Memory   *float64 `json:"memoryP95"`
	Used     *float64 `json:"filesystemPct"`
	Growth   *float64 `json:"growthPointsPerDay"`
	DaysLeft *float64 `json:"daysToFull"`
	Finding  string   `json:"finding"`
	Target   string   `json:"target,omitempty"`
	Saving   *float64 `json:"possibleDailyUSD"`
}

func p95(data []float64) *float64 {
	if len(data) == 0 {
		return nil
	}
	slices.Sort(data)
	return fleet.USD(data[int(math.Ceil(float64(len(data))*.95))-1])
}
func (u Usage) Analyze(rows []fleet.Row, end time.Time, days int) []Utilization {
	start := end.UTC().Truncate(time.Hour).Add(-time.Duration(days*24) * time.Hour)
	type hour map[string]float64
	byID := map[string]map[int]hour{}
	hours := days * 24
	created := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		created[row.ID] = row.Created
	}
	for _, s := range u.Samples {
		first, inScope := created[s.ID]
		if !inScope || s.At.Before(first) || s.At.Before(start) || !s.At.Before(end.UTC().Truncate(time.Hour)) {
			continue
		}
		n := int(s.At.Sub(start) / time.Hour)
		if byID[s.ID] == nil {
			byID[s.ID] = map[int]hour{}
		}
		m := byID[s.ID]
		if m[n] == nil {
			m[n] = hour{}
		}
		m[n][s.Metric] = max(*s.Value, m[n][s.Metric])
	}
	out := []Utilization{}
	for _, r := range rows {
		disk := r.Kind == "Disk"
		if !disk && r.Kind != "VM" && r.Kind != "Database" && r.Kind != "DB" {
			continue
		}
		item := Utilization{ID: r.ID, Name: r.Name, Account: r.Account, Kind: r.Kind, Class: r.Class, Finding: "Insufficient samples"}
		var cpu, mem, storage []float64
		var last int
		for h := 0; h < hours; h++ {
			bucket := byID[r.ID][h]
			if disk {
				if v, ok := bucket["filesystem"]; ok {
					storage = append(storage, v)
					last = h
				}
			} else {
				c, cok := bucket["cpu"]
				m, mok := bucket["memory"]
				if cok && mok {
					cpu = append(cpu, c)
					mem = append(mem, m)
					last = h
				}
			}
		}
		item.Hours = len(cpu) + len(storage)
		ready := item.Hours*5 >= 4*hours && last >= hours-4
		if disk {
			if len(storage) > 0 {
				item.Used = fleet.USD(storage[len(storage)-1])
			}
			if ready {
				item.Finding = "Within range"
				// Compare means of the first and last day so a single spike
				// cannot dominate growth estimates.
				avg := func(offset int) (float64, int) {
					sum, n := 0., 0
					for h := offset; h < offset+24; h++ {
						if v, ok := byID[r.ID][h]["filesystem"]; ok {
							sum += v
							n++
						}
					}
					return sum / float64(max(1, n)), n
				}
				a, n := avg(0)
				b, m := avg(hours - 24)
				if n >= 18 && m >= 18 {
					growth := (b - a) / float64(days-1)
					item.Growth = fleet.USD(growth)
					if growth > .01 {
						item.DaysLeft = fleet.USD((100 - *item.Used) / growth)
					}
				}
				switch {
				case *item.Used >= 85 || item.DaysLeft != nil && *item.DaysLeft <= 30:
					item.Finding = "Capacity risk"
				case *item.Used < 25 && *p95(storage) < 30:
					item.Finding = "Review disk capacity"
				}
			}
		} else {
			item.CPU = p95(cpu)
			item.Memory = p95(mem)
			if r.State != "running" {
				item.Finding = "Not running"
			} else if ready {
				c, m := *item.CPU, *item.Memory
				item.Finding = "Within range"
				switch {
				case c >= 85 || m >= 90:
					item.Finding = "Capacity risk"
				case c < 5 && m < 25:
					item.Finding = "Possibly idle"
				case c < 30 && m < 40:
					item.Finding = "Oversized candidate"
				}
				for _, a := range u.Alternatives {
					if item.Finding == "Capacity risk" || a.ID != r.ID || a.From != r.Class || r.Hourly == nil || *r.Hourly <= *a.Hourly ||
						(a.CPU >= 1 && a.Memory >= 1) || c/a.CPU > 65 || m/a.Memory > 70 ||
						cpu[len(cpu)-1]/a.CPU > 90 || mem[len(mem)-1]/a.Memory > 90 {
						continue
					}
					saving := (*r.Hourly - *a.Hourly) * 24
					if item.Saving == nil || saving > *item.Saving {
						item.Target = a.Class
						item.Saving = fleet.USD(saving)
						if item.Finding == "Within range" {
							item.Finding = "Oversized candidate"
						}
					}
				}
			}
		}
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b Utilization) int {
		if a.Hours == 0 && b.Hours > 0 {
			return 1
		}
		if a.Hours > 0 && b.Hours == 0 {
			return -1
		}
		return 0
	})
	return out
}

// Prometheus uses operator-supplied PromQL expressions. Queries should
// return hourly maxima with resource_id matching the inventory ID.
func Prometheus(ctx context.Context, base, token string, queries map[string]string, end time.Time, days int) (Usage, error) {
	var usage Usage
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || days < 7 || days > 30 {
		return usage, fmt.Errorf("expected a Prometheus base URL and 7 to 30 days")
	}
	localHTTP := u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
	if u.Scheme != "https" && !localHTTP {
		return usage, fmt.Errorf("expected HTTPS or loopback")
	}
	client := http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	end = end.UTC().Truncate(time.Hour)
	for key, expr := range queries {
		if expr == "" {
			continue
		}
		v := url.Values{"query": {expr}, "start": {strconv.FormatInt(end.Add(-time.Duration(days*24)*time.Hour).Unix(), 10)}, "end": {strconv.FormatInt(end.Add(-time.Hour).Unix(), 10)}, "step": {"3600"}}
		req, err := http.NewRequestWithContext(ctx, "POST", u.JoinPath("api/v1/query_range").String(), strings.NewReader(v.Encode()))
		if err != nil {
			return Usage{}, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return Usage{}, err
		}
		var result struct {
			Status   string
			Warnings []string
			Data     struct {
				ResultType string
				Result     []struct {
					Metric map[string]string
					Values [][]json.RawMessage
				}
			}
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 128<<20)).Decode(&result)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || len(result.Warnings) > 0 || result.Status != "success" || result.Data.ResultType != "matrix" {
			return Usage{}, fmt.Errorf("incomplete %s metrics (HTTP %d)", key, resp.StatusCode)
		}
		for _, row := range result.Data.Result {
			for _, pair := range row.Values {
				var ts float64
				var s string
				if len(pair) != 2 || json.Unmarshal(pair[0], &ts) != nil || json.Unmarshal(pair[1], &s) != nil {
					return Usage{}, fmt.Errorf("invalid %s pair", key)
				}
				value, err := strconv.ParseFloat(s, 64)
				if err != nil {
					return Usage{}, err
				}
				usage.Samples = append(usage.Samples, Sample{row.Metric["resource_id"], time.Unix(int64(ts), 0).UTC(), key, &value})
			}
		}
	}
	if len(usage.Samples) == 0 {
		return Usage{}, fmt.Errorf("no usage samples")
	}
	return usage, usage.Validate()
}
