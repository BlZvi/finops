package fleet

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
)

// BillingFile accepts the normalized daily CSV or a FOCUS CSV with billed
// charges. Billing and effective/amortized cost must never be added together.
func BillingFile(r io.Reader) ([]allocation.Charge, error) {
	b := bufio.NewReaderSize(r, 65536)
	head, _ := b.Peek(4096)
	first, _, _ := strings.Cut(strings.ToLower(string(head)), "\n")
	if !strings.Contains(first, "chargeperiodstart") {
		return allocation.ReadBillingCSV(b)
	}
	cr := csv.NewReader(b)
	hdr, err := cr.Read()
	if err != nil {
		return nil, err
	}
	cols := map[string]int{}
	for i, key := range hdr {
		name := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(key), "\ufeff"), "_", ""))
		if _, ok := cols[name]; ok {
			return nil, fmt.Errorf("duplicate FOCUS column %s", name)
		}
		cols[name] = i
	}
	for _, key := range []string{"chargeperiodstart", "billingcurrency", "billedcost", "providername"} {
		if _, ok := cols[key]; !ok {
			return nil, fmt.Errorf("missing FOCUS column %s", key)
		}
	}
	// Translate into the same validated daily schema as hand-supplied files.
	var body strings.Builder
	w := csv.NewWriter(&body)
	if err := w.Write([]string{"day", "cloud", "account", "currency", "cost", "service", "owner", "project", "ttl"}); err != nil {
		return nil, err
	}
	for i := 2; ; i++ {
		row, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		val := func(k string) string {
			if pos, ok := cols[k]; ok {
				return strings.TrimSpace(row[pos])
			}
			return ""
		}
		day := ""
		for _, format := range []string{time.RFC3339Nano, time.DateOnly, "2006-01-02 15:04:05", "2006-01-02 15:04:05Z07:00", "01/02/2006"} {
			d, err := time.Parse(format, val("chargeperiodstart"))
			if err == nil {
				day = d.UTC().Format(time.DateOnly)
				break
			}
		}
		provider := strings.ToLower(val("providername"))
		switch provider {
		case "amazon web services", "amazon web services, inc.", "aws":
			provider = "aws"
		case "microsoft azure", "microsoft", "azure":
			provider = "azure"
		case "google cloud", "google cloud platform", "gcp":
			provider = "gcp"
		default:
			return nil, fmt.Errorf("unsupported FOCUS provider at row %d", i)
		}
		account := val("subaccountid")
		if account == "" {
			account = val("billingaccountid")
		}
		raw := map[string]string{}
		if v := val("tags"); v != "" && v != "null" {
			if err := json.Unmarshal([]byte(v), &raw); err != nil {
				return nil, fmt.Errorf("expected JSON tags in FOCUS row %d", i)
			}
		}
		tags := map[string]string{}
		for name, v := range raw {
			k := strings.TrimPrefix(name, "user:")
			if old, ok := tags[k]; ok && old != v {
				return nil, fmt.Errorf("conflicting FOCUS tags on row %d", i)
			}
			tags[k] = v
		}
		a := Resolve(Resource{Tags: tags})
		if len(a.Conflicts) > 0 {
			return nil, fmt.Errorf("conflicting cost tags on row %d", i)
		}
		if err := w.Write([]string{day, provider, account, val("billingcurrency"), val("billedcost"), val("servicename"), a.Tags["owner"], a.Tags["project"], a.Tags["ttl"]}); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return allocation.ReadBillingCSV(strings.NewReader(body.String()))
}
