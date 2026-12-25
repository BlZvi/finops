package allocation

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// ReadBillingCSV accepts normalized daily net charges. Keep the first recorded
// day even if it predates the display range, so a relative TTL never resets.
func ReadBillingCSV(r io.Reader) ([]Charge, error) {
	reader := csv.NewReader(r)
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("expected a billing CSV header")
	}
	fields := map[string]int{}
	for i, field := range header {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(field, "\ufeff")))
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("duplicate CSV column %q", key)
		}
		fields[key] = i
	}
	for _, key := range []string{"day", "cloud", "account", "currency", "cost"} {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("billing CSV needs a %q column", key)
		}
	}
	first := map[Group]time.Time{}
	var charges []Charge
	for n := 2; ; n++ {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("billing CSV row %d: %w", n, err)
		}
		value := func(key string) string {
			if i, ok := fields[key]; ok {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		g := Group{Cloud: strings.ToLower(value("cloud")), Account: value("account"), Currency: strings.ToUpper(value("currency")), Owner: value("owner"), Project: value("project"), TTL: value("ttl")}
		if (g.Cloud != "aws" && g.Cloud != "azure" && g.Cloud != "gcp") || g.Account == "" || g.Currency == "" {
			return nil, fmt.Errorf("billing CSV row %d needs a valid cloud, account and currency", n)
		}
		d, err := time.Parse(time.DateOnly, value("day"))
		if err != nil {
			return nil, fmt.Errorf("billing CSV row %d needs a YYYY-MM-DD day", n)
		}
		cost, err := strconv.ParseFloat(value("cost"), 64)
		if err != nil || math.IsNaN(cost) || math.IsInf(cost, 0) {
			return nil, fmt.Errorf("invalid billing CSV cost at row %d", n)
		}
		if first[g].IsZero() || first[g].After(d) {
			first[g] = d
		}
		service := value("service")
		if service == "" {
			service = "All services"
		}
		charges = append(charges, Charge{Group: g, Day: d, Cost: cost, Service: service})
	}
	for i := range charges {
		charges[i].First = first[charges[i].Group]
	}
	return charges, nil
}
