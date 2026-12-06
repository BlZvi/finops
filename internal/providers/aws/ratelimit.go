package aws

import (
	"context"
	"sync"

	"golang.org/x/time/rate"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

var (
	ceMu      sync.Mutex
	ceLimiter = rate.NewLimiter(5, 5)
)

// SetCostExplorerRPS sets the process-wide Cost Explorer request rate. Every account and connection
// shares one limiter, so a large organization cannot burst into throttling. rps <= 0 disables it.
func SetCostExplorerRPS(rps float64) {
	ceMu.Lock()
	defer ceMu.Unlock()
	if rps <= 0 {
		ceLimiter = rate.NewLimiter(rate.Inf, 1)
		return
	}
	burst := int(rps)
	if burst < 1 {
		burst = 1
	}
	ceLimiter = rate.NewLimiter(rate.Limit(rps), burst)
}

// beforeCE waits for the limiter and counts one billed request.
func beforeCE(ctx context.Context) error {
	ceMu.Lock()
	l := ceLimiter
	ceMu.Unlock()
	if err := l.Wait(ctx); err != nil {
		return err
	}
	core.BilledAPIRequests.Add(1)
	return nil
}
