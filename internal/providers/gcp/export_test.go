package gcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// fakeBigQuery answers table metadata and queries, and records the queries.
type fakeBigQuery struct {
	mu       sync.Mutex
	queries  []string
	metadata string
	schema   string
	rows     string
}

func (f *fakeBigQuery) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	b, _ := io.ReadAll(r.Body)
	result := `"jobReference":{"projectId":"central","jobId":"j","location":"US"},"jobComplete":true,"totalRows":"2","schema":{"fields":[` + f.schema + `]},"rows":[` + f.rows + `]`
	switch {
	case strings.Contains(r.URL.Path, "/tables/"):
		_, _ = io.WriteString(w, f.metadata)
	case r.Method == http.MethodPost:
		f.queries = append(f.queries, string(b))
		if strings.HasSuffix(r.URL.Path, "/queries") {
			_, _ = io.WriteString(w, "{"+result+"}")
			return
		}
		_, _ = io.WriteString(w, `{"jobReference":{"projectId":"central","jobId":"j","location":"US"},"status":{"state":"DONE"},"configuration":{"query":{}}}`)
	default:
		_, _ = io.WriteString(w, "{"+result+"}")
	}
}

func fields(names ...string) string {
	var out []string
	for _, n := range names {
		typ := "STRING"
		switch n {
		case "day":
			typ = "DATE"
		case "cost":
			typ = "FLOAT"
		}
		out = append(out, `{"name":"`+n+`","type":"`+typ+`"}`)
	}
	return strings.Join(out, ",")
}

func row(values ...string) string {
	type cell struct {
		V string `json:"v"`
	}
	var cells []cell
	for _, v := range values {
		cells = append(cells, cell{v})
	}
	b, _ := json.Marshal(map[string]any{"f": cells})
	return string(b)
}

// sharedProviders builds one provider per project over one export, as a connection does.
func sharedProviders(t *testing.T, f *fakeBigQuery, projects ...string) map[string]*Provider {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	opts := []option.ClientOption{option.WithEndpoint(srv.URL), option.WithoutAuthentication()}
	export := &Export{MaxBytesBilled: 5 << 30}
	out := map[string]*Provider{}
	for _, id := range projects {
		out[id] = NewProviderWithOptions(id, opts, "bill.ds.export")
		out[id].SetJobProject("central")
		out[id].ShareExport(export)
	}
	return out
}

func TestProjectsShareOneQuery(t *testing.T) {
	f := &fakeBigQuery{metadata: `{"timePartitioning":{"type":"DAY"}}`,
		schema: fields("project_id", "day", "service", "region", "usage_type", "labels", "cost", "currency"),
		rows: row("a", "2026-03-02", "Compute", "us", "sku", `[{"key":"Team","value":"x"}]`, "10", "USD") + "," +
			row("b", "2026-03-02", "SQL", "us", "sku", `[]`, "20", "USD")}
	ps := sharedProviders(t, f, "a", "b")
	day := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for id, want := range map[string]float64{"a": 10, "b": 20} {
		wg.Go(func() {
			rows, err := ps[id].CollectDaily(context.Background(), id, day, day)
			if err != nil {
				t.Error(err)
				return
			}
			base := withoutTags(rows)
			if len(base) != 1 || base[0].Cost != want {
				t.Errorf("%s: %+v", id, rows)
			}
			if id == "a" && len(rows) != 2 {
				t.Errorf("tag row missing: %+v", rows)
			}
		})
	}
	wg.Wait()
	if len(f.queries) != 1 {
		t.Fatalf("%d queries for two projects, want 1", len(f.queries))
	}
	for _, want := range []string{"IN UNNEST(@projects)", "_PARTITIONTIME \\u003e= @partition", "2026-03-01", `"5368709120"`} {
		if !strings.Contains(f.queries[0], want) {
			t.Errorf("query lacks %s:\n%s", want, f.queries[0])
		}
	}
}

func TestAllocationsShareOneQuery(t *testing.T) {
	f := &fakeBigQuery{metadata: `{"timePartitioning":{"type":"DAY","field":"export_time"}}`,
		schema: fields("project_id", "day", "currency", "service", "owner", "project_tag", "ttl", "cost"),
		rows: row("a", "2026-03-02", "USD", "Compute", "dana", "p", "7d", "10") + "," +
			row("b", "2026-03-02", "USD", "SQL", "lee", "p", "7d", "20")}
	ps := sharedProviders(t, f, "a", "b")
	day := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	for id, owner := range map[string]string{"a": "dana", "b": "lee"} {
		rows, err := ps[id].CollectAllocations(context.Background(), id, day, day, core.AllocationKeys{Owner: "owner", Project: "project", TTL: "ttl"})
		if err != nil || len(rows) != 1 || rows[0].Tags["owner"] != owner {
			t.Fatal(id, rows, err)
		}
	}
	if len(f.queries) != 1 || !strings.Contains(f.queries[0], "export_time \\u003e= @partition") {
		t.Fatal(f.queries)
	}
}

// A view or a table partitioned by something unknown must still return complete results.
func TestUnknownPartitioningIsNotFiltered(t *testing.T) {
	for _, meta := range []string{`{}`, `{"timePartitioning":{"type":"DAY","field":"loaded_at"}}`} {
		f := &fakeBigQuery{metadata: meta, schema: fields("project_id", "day", "service", "region", "usage_type", "labels", "cost", "currency"),
			rows: row("a", "2026-03-02", "Compute", "us", "sku", `[]`, "10", "USD")}
		day := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
		if _, err := sharedProviders(t, f, "a")["a"].CollectDaily(context.Background(), "a", day, day); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(f.queries[0], "@partition") {
			t.Fatal(meta, f.queries[0])
		}
	}
}
