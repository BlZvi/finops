package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

func respond(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("encode dashboard response: %v", err)
	}
}
func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		fail(w, 415, "expected application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, 400, "invalid JSON request")
		return false
	}
	return true
}

var dimensions = []string{"cloud", "account", "owner", "project", "team", "environment", "cost_center", "pipeline", "run_id", "stack", "state", "kind", "status", "id"}

func inventoryParams(q url.Values) (string, float64, map[string]string, error) {
	span := q.Get("range")
	if span == "" {
		span = "1mo"
	}
	filters := map[string]string{}
	for key, values := range q {
		if len(values) != 1 {
			return "", 0, nil, fmt.Errorf("duplicate parameter %s", key)
		}
		if slices.Contains(dimensions, key) {
			if values[0] != "" || key == "owner" {
				filters[key] = values[0]
			}
		} else if !slices.Contains([]string{"range", "budget", "within"}, key) {
			return "", 0, nil, fmt.Errorf("unsupported parameter %s", key)
		}
	}
	var budget float64
	if q.Get("budget") != "" {
		n, err := strconv.ParseFloat(q.Get("budget"), 64)
		if err != nil || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", 0, nil, fmt.Errorf("expected a positive USD budget")
		}
		budget = n
	}
	return span, budget, filters, nil
}

func mountV1(mux *http.ServeMux, load Loader, history HistoryLoader, snap *fleet.Snapshot) {
	mux.HandleFunc("GET /api/v1/allocations", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		result, err := load(ctx)
		if err != nil {
			fail(w, 503, "allocation report unavailable")
			return
		}
		respond(w, result)
	})
	for _, path := range []string{"costs", "history", "anomalies"} {
		mux.HandleFunc("GET /api/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			for k, v := range q {
				if len(v) != 1 || !slices.Contains([]string{"range", "through", "cloud", "account", "currency", "owner", "project", "service"}, k) {
					fail(w, 400, "invalid history filter")
					return
				}
			}
			now := time.Now().UTC()
			p, err := allocation.HistoryPeriod(now, q.Get("range"), q.Get("through"))
			if err != nil {
				fail(w, 400, err.Error())
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			h, err := history(ctx, now, p)
			if err != nil {
				fail(w, 503, "billing history unavailable")
				return
			}
			lines := []allocation.Series{}
			daily := map[string]map[string]float64{}
			for _, l := range h.Lines {
				if q.Get("cloud") != "" && q.Get("cloud") != l.Cloud || q.Get("account") != "" && q.Get("account") != l.Account ||
					q.Get("currency") != "" && q.Get("currency") != l.Currency || q.Get("owner") != "" && q.Get("owner") != l.Owner ||
					q.Get("project") != "" && q.Get("project") != l.Project || q.Get("service") != "" && q.Get("service") != l.Service {
					continue
				}
				lines = append(lines, l)
				if daily[l.Currency] == nil {
					daily[l.Currency] = map[string]float64{}
				}
				for d, n := range l.Daily {
					daily[l.Currency][d] += n
				}
			}
			h.Lines = lines
			if path == "history" {
				respond(w, h)
				return
			}
			totals := map[string]float64{}
			anomalies := []map[string]any{}
			recorded := map[string]int{}
			for currency, values := range daily {
				for d := p.From; d.Before(p.Until); d = d.AddDate(0, 0, 1) {
					day := d.Format(time.DateOnly)
					value, ok := values[day]
					if !ok {
						continue
					}
					totals[currency] += value
					recorded[currency]++
					if path != "anomalies" {
						continue
					}
					base := 0.0
					complete := true
					for back := 1; back <= 7; back++ {
						v, exists := values[d.AddDate(0, 0, -back).Format(time.DateOnly)]
						if !exists {
							complete = false
							break
						}
						base += v / 7
					}
					if complete && base > 0 && value >= 1.5*base {
						anomalies = append(anomalies, map[string]any{"currency": currency, "day": day, "cost": value, "baseline": base, "increase": value - base})
					}
				}
			}
			result := map[string]any{"from": h.From, "through": h.Through, "demo": h.Demo, "csv": h.CSV, "sources": h.Sources, "totals": totals, "recordedDays": recorded}
			if path == "anomalies" {
				result["anomalies"] = anomalies
			}
			respond(w, result)
		})
	}
	for _, path := range []string{"resources", "forecast", "waste", "expiring", "tags/coverage", "kubernetes"} {
		mux.HandleFunc("GET /api/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			if snap == nil {
				fail(w, 404, "No inventory loaded. Start the dashboard with --inventory FILE.")
				return
			}
			q := r.URL.Query()
			span, budget, filters, err := inventoryParams(q)
			if err != nil {
				fail(w, 400, err.Error())
				return
			}
			f, rows, err := snap.Analyze(span, budget, filters)
			if err != nil {
				fail(w, 400, err.Error())
				return
			}
			switch path {
			case "forecast":
				respond(w, f)
				return
			case "tags/coverage":
				respond(w, map[string]any{"asOf": f.AsOf, "end": f.End, "demo": f.Demo, "coverage": f.Coverage, "unpriced": f.Unpriced})
				return
			case "kubernetes":
				respond(w, snap.Kubernetes(rows, filters))
				return
			case "waste":
				rows = slices.DeleteFunc(rows, func(r fleet.Row) bool { return r.Finding == "" })
			case "expiring":
				within := q.Get("within")
				if within == "" {
					within = "24h"
				}
				h, err := allocation.Horizons(f.AsOf, []string{within})
				if err != nil {
					fail(w, 400, err.Error())
					return
				}
				rows = slices.DeleteFunc(rows, func(r fleet.Row) bool {
					d, err := time.Parse(time.RFC3339Nano, r.Expires)
					return err != nil || !d.After(f.AsOf) || d.After(h[0].End)
				})
			}
			respond(w, map[string]any{"scope": f, "count": len(rows), "resources": rows})
		})
	}
	mux.HandleFunc("GET /api/v1/resources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if snap != nil {
			_, rows, _ := snap.Analyze("1mo", 0, map[string]string{"id": r.PathValue("id")})
			if len(rows) == 1 {
				respond(w, map[string]any{"demo": snap.Demo, "asOf": snap.AsOf, "resource": rows[0]})
				return
			}
		}
		fail(w, 404, "resource not found")
	})
	mux.HandleFunc("POST /api/v1/estimate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Hourly   *float64 `json:"hourlyUSD"`
			Quantity int      `json:"quantity"`
			Range    string   `json:"range"`
			TTL      string   `json:"ttl"`
			Schedule string   `json:"schedule"`
		}
		if !readRequest(w, r, &in) {
			return
		}
		if in.Hourly == nil || *in.Hourly < 0 || *in.Hourly > 1e9 || in.Quantity < 1 || in.Quantity > 1000000 || in.Schedule != "" && in.Schedule != "business-hours" {
			fail(w, 400, "provide hourlyUSD, quantity and a valid schedule")
			return
		}
		now := time.Now().UTC().Truncate(time.Second)
		s := fleet.Snapshot{AsOf: now, Source: "Proposed workload", Resources: []fleet.Resource{{Kind: "VM", State: "running", Created: now, Hourly: fleet.USD(*in.Hourly * float64(in.Quantity)), Tags: map[string]string{"ttl": in.TTL, "schedule": in.Schedule}}}}
		f, rows, err := s.Analyze(in.Range, 0, nil)
		if err != nil || rows[0].Status == "invalid" {
			fail(w, 400, "invalid range or TTL")
			return
		}
		respond(w, map[string]any{"estimate": f, "ttlStatus": rows[0].Status, "expires": rows[0].Expires})
	})
	mux.HandleFunc("POST /api/v1/actions/preview", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID       string `json:"id"`
			Action   string `json:"action"`
			Duration string `json:"duration"`
		}
		if !readRequest(w, r, &in) {
			return
		}
		if snap == nil || in.ID == "" {
			fail(w, 404, "resource not found")
			return
		}
		_, rows, _ := snap.Analyze("1mo", 0, map[string]string{"id": in.ID})
		if len(rows) != 1 {
			fail(w, 404, "resource not found")
			return
		}
		plan, err := fleet.Preview(snap.AsOf, rows[0], in.Action, in.Duration)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, plan)
	})
}
