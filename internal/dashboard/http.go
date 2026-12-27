// Package dashboard serves embedded assets and the read-only allocation API.
package dashboard

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

//go:embed web/*
var assets embed.FS

type Loader func(context.Context) (allocation.Report, error)
type HistoryLoader func(context.Context, time.Time, allocation.Period) (allocation.History, error)

func Handler(load Loader, history HistoryLoader) http.Handler {
	return WithInventory(load, history, nil)
}
func WithInventory(load Loader, history HistoryLoader, snap *fleet.Snapshot) http.Handler {
	var d Data
	if snap != nil {
		d.Snapshots = []fleet.Snapshot{*snap}
	}
	return WithData(load, history, d)
}
func buildHandler(load Loader, history HistoryLoader, d Data) http.Handler {
	var snap *fleet.Snapshot
	if n := len(d.Snapshots); n > 0 {
		snap = &d.Snapshots[n-1]
	}
	mux := http.NewServeMux()
	mountV1(mux, load, history, snap)
	mountInsights(mux, d, history)
	for route, name := range map[string]string{"/{$}": "index.html", "/app.css": "app.css", "/app.js": "app.js", "/history.js": "history.js", "/fleet.js": "fleet.js", "/insights.js": "insights.js", "/insights.css": "insights.css", "/icon.svg": "icon.svg", "/api/v1/openapi.json": "openapi.json"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			b, err := assets.ReadFile("web/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if name == "index.html" && snap != nil && !snap.Demo {
				b = bytes.Replace(b, []byte("<body>"), []byte(`<body data-home="resources">`), 1)
			}
			contentType := mime.TypeByExtension(path.Ext(name))
			if name == "openapi.json" {
				contentType = "application/json"
			}
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(b)
		})
	}
	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now().UTC()
		p, err := allocation.HistoryPeriod(now, r.URL.Query().Get("range"), r.URL.Query().Get("through"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		result, err := history(ctx, now, p)
		if err != nil {
			log.Printf("billing history: %v", err)
			http.Error(w, "Billing history unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	mux.HandleFunc("GET /api/allocations", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		result, err := load(ctx)
		if err != nil {
			log.Printf("allocation report: %v", err)
			http.Error(w, "Cost data unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	return GuardHost(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	}))
}

// GuardHost stops DNS rebinding: a website that points its own name at 127.0.0.1 could read this
// unauthenticated service through the visitor's browser. Connections over loopback must name a
// loopback host. Others, such as Cloud Run, rely on the access control in front of them.
func GuardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && a.IP.IsLoopback() {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil { // no port
				host = strings.Trim(r.Host, "[]")
			}
			if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
				http.Error(w, "Unexpected Host header", http.StatusMisdirectedRequest)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
