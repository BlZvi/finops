package aws

import (
	"context"
	"testing"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestCostExplorerLimiterPacesAndCounts(t *testing.T) {
	defer SetCostExplorerRPS(5)
	SetCostExplorerRPS(10) // burst 10, then one request per 100ms
	before := core.BilledAPIRequests.Load()
	start := time.Now()
	for i := 0; i < 13; i++ { // 3 beyond the burst
		if err := beforeCE(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	if elapsed < 250*time.Millisecond {
		t.Fatalf("13 requests at 10 rps (burst 10) finished in %v; limiter is not pacing", elapsed)
	}
	if got := core.BilledAPIRequests.Load() - before; got != 13 {
		t.Fatalf("counted %d billed requests, want 13", got)
	}
}

func TestCostExplorerLimiterHonorsCancel(t *testing.T) {
	defer SetCostExplorerRPS(5)
	SetCostExplorerRPS(1)
	_ = beforeCE(context.Background()) // drain the burst
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	before := core.BilledAPIRequests.Load()
	if err := beforeCE(ctx); err == nil {
		t.Fatal("expected context error while waiting for the limiter")
	}
	if core.BilledAPIRequests.Load() != before {
		t.Fatal("a request that never went out was counted as billed")
	}
}

func TestUnlimitedWhenDisabled(t *testing.T) {
	defer SetCostExplorerRPS(5)
	SetCostExplorerRPS(0)
	start := time.Now()
	for i := 0; i < 200; i++ {
		if err := beforeCE(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatal("limiter still pacing when disabled")
	}
}
