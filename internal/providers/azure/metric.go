package azure

import (
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// exportType is the Cost Management query type for the configured cost definition.
func exportType() armcostmanagement.ExportType {
	if core.CostMetric == core.MetricActual {
		return armcostmanagement.ExportTypeActualCost
	}
	return armcostmanagement.ExportTypeAmortizedCost
}
