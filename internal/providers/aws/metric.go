package aws

import "github.com/BlZvi/finops-dashboard/internal/core"

// ceMetric is the Cost Explorer metric for the configured cost definition.
func ceMetric() string {
	if core.CostMetric == core.MetricActual {
		return "UnblendedCost"
	}
	return "AmortizedCost"
}
