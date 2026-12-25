package dashboard

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

func TestCostAndInventoryAPI(t *testing.T) {
	snap := fleet.Demo(time.Now())
	if err := snap.Prepare(nil); err != nil {
		t.Fatal(err)
	}
	history := func(_ context.Context, _ time.Time, p allocation.Period) (allocation.History, error) {
		series := func(currency, owner string, cost float64) allocation.Series {
			l := allocation.Series{Dimensions: allocation.Dimensions{Currency: currency, Owner: owner}, Daily: map[string]float64{}}
			for i := 1; i <= 8; i++ {
				if i == 4 && currency == "EUR" {
					continue
				}
				n := cost
				if i == 1 {
					n *= 2
				}
				l.Daily[p.Until.AddDate(0, 0, -i).Format(time.DateOnly)] = n
			}
			return l
		}
		return allocation.History{Lines: []allocation.Series{series("USD", "alice", 10), series("EUR", "alice", 1), series("USD", "other", 999)}}, nil
	}
	h := WithInventory(func(context.Context) (allocation.Report, error) { return allocation.Report{}, nil }, history, &snap)
	do := func(status int, method, path, body string) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s got %d: %.200s", method, path, w.Code, w.Body.String())
		}
		if status != 200 {
			return nil
		}
		var d map[string]any
		if w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatalf("invalid response %s", path)
		}
		return d
	}
	get := func(path string) map[string]any { return do(200, "GET", path, "") }
	id := snap.Resources[0].ID
	if get("resources/" + url.PathEscape(id))["resource"].(map[string]any)["id"] != id {
		t.Fatal("lost slash-delimited id")
	}
	if get("forecast?range=2w&cloud=aws")["count"] != 4.0 {
		t.Fatal("cloud filter")
	}
	if get("resources?owner=")["count"] != 0.0 {
		t.Fatal("unassigned owner filter")
	}
	if get("resources?kind=Disk&cloud=azure")["count"] != 1.0 {
		t.Fatal("type filter")
	}
	if len(get("kubernetes?owner=nobody")["pods"].([]any)) != 0 {
		t.Fatal("unrelated pods")
	}
	for _, path := range []string{"waste", "expiring?within=2d", "tags/coverage", "history", "allocations", "openapi.json"} {
		get(path)
	}
	report := get("anomalies?range=7d&owner=alice")
	totals := report["totals"].(map[string]any)
	if totals["EUR"] != 7.0 || totals["USD"] != 80.0 || len(report["anomalies"].([]any)) != 1 {
		t.Fatalf("currency or missing-day error %+v", report)
	}
	if get("costs?currency=EUR")["totals"].(map[string]any)["USD"] != nil {
		t.Fatal("currency leaked")
	}
	for _, p := range []string{"resources?range=0d", "resources?what=input", "forecast?budget=NaN", "costs?range=1h", "forecast?owner=a&owner=b"} {
		do(400, "GET", p, "")
	}
	result := do(200, "POST", "estimate", `{"hourlyUSD":0.15,"quantity":4,"range":"1mo","ttl":"72h"}`)
	if math.Abs(result["estimate"].(map[string]any)["plannedUSD"].(float64)-43.20) > .001 {
		t.Fatalf("%+v", result)
	}
	for _, data := range []string{`{"hourlyUSD":1,"quantity":1,"ttl":"bad","range":"1mo"}`, `{"unknown":true}`, `{} {}`} {
		do(400, "POST", "estimate", data)
	}
	plan := do(200, "POST", "actions/preview", `{"id":"`+id+`","action":"stop"}`)
	if plan["previewOnly"] != true {
		t.Fatal("mutation endpoint")
	}
	do(400, "POST", "actions/preview", `{"id":"`+id+`","action":"delete"}`)
	do(404, "POST", "actions/execute", `{}`)
	do(405, http.MethodDelete, "resources/"+url.PathEscape(id), "")
}
