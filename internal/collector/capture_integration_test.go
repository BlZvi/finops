//go:build integration

package collector

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/notify"
)

type captured struct {
	url string
	mu  sync.Mutex
	evs []notify.Event
}

func (c *captured) count(typ string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func captureEvents(t *testing.T) *captured {
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e notify.Event
		if json.NewDecoder(r.Body).Decode(&e) == nil {
			c.mu.Lock()
			c.evs = append(c.evs, e)
			c.mu.Unlock()
		}
	}))
	t.Cleanup(srv.Close)
	c.url = srv.URL
	return c
}
