package gcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
