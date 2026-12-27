package gcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestAuditTellsFailureFromNothingFound(t *testing.T) {
	for reason, failed := range map[string]bool{"forbidden": true, "accessNotConfigured": false} { // API never enabled: no VMs
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"error":{"code":403,"message":"no","errors":[{"reason":"`+reason+`","message":"no"}]}}`)
		}))
		p := NewProviderWithOptions("p", []option.ClientOption{option.WithEndpoint(srv.URL), option.WithoutAuthentication()}, "")
		r, err := p.RunAudit(context.Background(), "p", core.AuditOptions{CheckStopped: true})
		srv.Close()
		if err != nil || r.Failed(core.CheckVMs) != failed {
			t.Errorf("%s: %+v %v", reason, r, err)
		}
	}
}

func TestInventoryRejectsIncompleteGCP(t *testing.T) {
	for _, path := range []string{"instances", "disks"} {
		t.Run(path, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/"+path):
					_, _ = io.WriteString(w, `{"unreachables":["zones/us-central1-a"]}`)
				case strings.HasSuffix(r.URL.Path, "/instances"):
					_, _ = io.WriteString(w, `{"warning":{"code":"NO_RESULTS_ON_PAGE"}}`)
				default:
					_, _ = io.WriteString(w, `{"projectId":"p"}`)
				}
			}))
			defer srv.Close()
			p := NewProviderWithOptions("p", []option.ClientOption{option.WithEndpoint(srv.URL), option.WithoutAuthentication()}, "")
			r, err := p.Inventory(context.Background())
			if len(r) != 0 || err == nil || !strings.Contains(err.Error(), "incomplete GCP") {
				t.Fatal(r, err)
			}
		})
	}
}

func TestAuditUnusedGCP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/disks"):
			_, _ = io.WriteString(w, `{"items":{"zones/us-central1-a":{"disks":[
    {"name":"disk","id":"123","sizeGb":"100","type":"pd-balanced","status":"READY","zone":"zones/us-central1-a","labels":{"owner":"ops"}},
    {"name":"mounted","status":"READY","users":["instance"]},
    {"name":"pending","status":"CREATING"}]}}}`)
		case r.URL.Query().Get("pageToken") == "2":
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"error":{"code":403,"message":"denied"}}`)
		default:
			_, _ = io.WriteString(w, `{"nextPageToken":"2","items":{"regions/europe-west1":{"addresses":[
    {"id":"15","addressType":"EXTERNAL","status":"RESERVED","address":"192.0.2.5"},
    {"id":"16","addressType":"INTERNAL","status":"RESERVED","address":"10.0.0.5"},
    {"id":"17","addressType":"EXTERNAL","status":"IN_USE","address":"192.0.2.6"},
    {"id":"18","addressType":"EXTERNAL","status":"RESERVED","users":["resource"],"address":"192.0.2.7"}]}}}`)
		}
	}))
	defer srv.Close()
	p := NewProviderWithOptions("project", []option.ClientOption{option.WithEndpoint(srv.URL), option.WithoutAuthentication()}, "")
	r, err := p.RunAudit(context.Background(), "project", core.AuditOptions{CheckUnused: true})
	if err != nil || r.Failed(core.CheckVolumes) || !r.Failed(core.CheckIPs) || len(r.UnusedVolumes) != 1 || len(r.UnusedIPs) != 1 {
		t.Fatal(r, err)
	}
	if v := r.UnusedVolumes[0]; v.Tags["owner"] != "ops" || v.MonthlyCost <= 0 || v.Region != "us-central1-a" {
		t.Fatal(v)
	}
	if v := r.UnusedIPs[0]; v.ID != "15" || v.MonthlyCost != 7.30 || v.Region != "europe-west1" {
		t.Fatal(v)
	}
	if items, err := p.UnusedIPs(context.Background()); err == nil || items != nil {
		t.Fatal("partial inventory published", items, err)
	}
}
