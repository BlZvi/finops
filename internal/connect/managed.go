package connect

import (
	"fmt"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// ManagedAllocations validates the entire Cloud Run configuration offline.
// A billing worker uses its own attached identity, with no stored keys.
func ManagedAllocations(worker string, files []SpecFile) ([]store.Connection, error) {
	if worker == "" || len(files) == 0 {
		return nil, fmt.Errorf("--load-allocations requires --worker and a nonempty connections list")
	}
	var rows []store.Connection
	names := map[string]bool{}
	for _, f := range files {
		if names[f.Name] || f.Discover || len(f.Secret) != 0 || f.Worker != worker || f.Params["billing_mode"] != core.AllocationUsage || f.Params["service_account"] != "" {
			return nil, fmt.Errorf("connection %q must be a unique, keyless allocation reader on worker %q", f.Name, worker)
		}
		names[f.Name] = true
		s, err := f.Resolve()
		if err != nil {
			return nil, err
		}
		switch {
		case s.Cloud == core.CloudGCP && s.Method == "adc":
			err = s.require("project_id", "billing_export_table", "job_project")
		case s.Cloud == core.CloudAWS && s.Method == "gcp_federation":
			err = s.require("role_arn", "audience")
		case s.Cloud == core.CloudAzure && s.Method == "federated_gcp":
			err = s.require("subscription_id", "tenant_id", "client_id")
		default:
			return nil, fmt.Errorf("unsupported managed reader %s/%s", s.Cloud, s.Method)
		}
		if err != nil {
			return nil, err
		}
		c, err := ToStore(s)
		if err != nil {
			return nil, err
		}
		rows = append(rows, c)
	}
	return rows, nil
}
