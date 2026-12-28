package aws

import (
	"testing"

	"github.com/BlZvi/finops/internal/core"
)

func TestCEMetricFollowsConfig(t *testing.T) {
	defer func(m string) { core.CostMetric = m }(core.CostMetric)
	core.CostMetric = core.MetricAmortized
	if ceMetric() != "AmortizedCost" {
		t.Fatal(ceMetric())
	}
	core.CostMetric = core.MetricActual
	if ceMetric() != "UnblendedCost" {
		t.Fatal(ceMetric())
	}
}
