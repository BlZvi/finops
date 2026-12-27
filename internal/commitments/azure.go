package commitments

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// readRows handles Azure's optional UTF-8 BOM and case differences between
// export versions. Read only the named columns and stream the raw detail file.
func readRows(src io.Reader, fields []string, visit func([]string) error) error {
	buffer := bufio.NewReader(src)
	if prefix, _ := buffer.Peek(3); string(prefix) == "\ufeff" {
		_, _ = buffer.Discard(3)
	}
	reader := csv.NewReader(buffer)
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil {
		return fmt.Errorf("reading CSV header: %w", err)
	}
	index := map[string]int{}
	for i, name := range header {
		name = strings.ToLower(strings.TrimSpace(name))
		if _, exists := index[name]; exists {
			return fmt.Errorf("duplicate column %q", name)
		}
		index[name] = i
	}
	if i, ok := index["billingcurrencycode"]; ok {
		index["billingcurrency"] = i
	}
	columns := make([]int, len(fields))
	for i, field := range fields {
		n, ok := index[strings.ToLower(field)]
		if !ok {
			return fmt.Errorf("missing %s column", field)
		}
		columns[i] = n
	}
	row := make([]string, len(fields))
	for n := 2; ; n++ {
		values, err := reader.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for i, col := range columns {
			row[i] = strings.TrimSpace(values[col])
		}
		if err := visit(row); err != nil {
			return fmt.Errorf("record %d: %w", n, err)
		}
	}
}

// AzureCoverage computes combined coverage on the union of eligible meters.
// A dual-eligible meter contributes only once. Use PAYG-equivalent amounts,
// since prepaid usage can have a zero invoice cost.
func AzureCoverage(details, catalog io.Reader, subscription string, from, until time.Time) ([]Line, error) {
	eligible := map[string]bool{}
	err := readRows(catalog, []string{"MeterId", "x_CommitmentDiscountSpendEligibility", "x_CommitmentDiscountUsageEligibility"}, func(row []string) error {
		id := strings.ToLower(row[0])
		if id == "" {
			return fmt.Errorf("missing meter ID")
		}
		for _, status := range row[1:] {
			if status != "Eligible" && status != "Not Eligible" {
				return fmt.Errorf("unknown eligibility value")
			}
		}
		value := row[1] == "Eligible" || row[2] == "Eligible"
		if prev, ok := eligible[id]; ok && prev != value {
			return fmt.Errorf("inconsistent meter eligibility")
		}
		eligible[id] = value
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read Azure eligibility: %w", err)
	}
	if len(eligible) == 0 {
		return nil, fmt.Errorf("empty Azure eligibility catalog")
	}
	type scope struct{ service, currency string }
	type amounts struct{ covered, total float64 }
	totals := map[scope]amounts{}
	fields := []string{"SubscriptionId", "Date", "ChargeType", "MeterId", "PricingModel", "MeterCategory", "BillingCurrency", "paygCostInBillingCurrency"}
	err = readRows(details, fields, func(row []string) error {
		if !strings.EqualFold(row[0], subscription) || !strings.EqualFold(row[2], "Usage") {
			return nil
		}
		date, err := time.Parse(time.DateOnly, row[1])
		if err != nil {
			date, err = time.Parse("1/2/2006", row[1])
		}
		if err != nil {
			return fmt.Errorf("invalid usage date")
		}
		if date.Before(from) || !date.Before(until) {
			return nil
		}
		var covered bool
		switch strings.ToLower(row[4]) {
		case "reservation", "reservations", "savingsplan":
			covered = true
		case "ondemand":
			if !eligible[strings.ToLower(row[3])] {
				return nil
			}
		case "spot", "spotplus", "flexplan":
			return nil
		default:
			return fmt.Errorf("unknown pricing model")
		}
		key := scope{row[5], strings.ToUpper(row[6])}
		amount, err := strconv.ParseFloat(row[7], 64)
		if err != nil || !finite(amount) || amount < 0 || len(key.currency) != 3 || key.service == "" || row[3] == "" {
			return fmt.Errorf("invalid meter, currency or PAYG amount")
		}
		sum := totals[key]
		if covered {
			sum.covered += amount
		}
		sum.total += amount
		totals[key] = sum
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read Azure details: %w", err)
	}
	lines := make([]Line, 0, len(totals))
	for key, sum := range totals {
		l := Line{Cloud: "azure", Account: subscription, Service: key.service, Currency: key.currency, Unit: key.currency, Kind: "Savings Plans + reservations"}
		if err := l.Measure(sum.covered, sum.total); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	slices.SortFunc(lines, func(a, b Line) int {
		if a.Currency == b.Currency {
			return strings.Compare(a.Service, b.Service)
		}
		return strings.Compare(a.Currency, b.Currency)
	})
	return lines, nil
}
