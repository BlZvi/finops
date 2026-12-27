// Package prices resolves exact inventory classes against public USD catalogs.
// It sends provider names, regions and SKU dimensions only, never resource IDs.
package prices

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

const hours = 730

type Options struct {
	DiscountPct  float64
	GoogleAPIKey string
	Transport    http.RoundTripper
}

type key struct{ cloud, location, kind, class string }

// Cache belongs to one serial inventory loop. Only retain exact SKU dimensions
// and reviewed rates. Unknown meters are retried on the next catalog refresh.
type Cache struct {
	at       time.Time
	known    map[key]bool
	rates    []fleet.SKU
	missing  []string
	discount float64
}

func (c *Cache) Rates(ctx context.Context, s fleet.Snapshot, opts Options) ([]fleet.SKU, []string, error) {
	requested := requestedClasses(s)
	refresh := c.known == nil || c.discount != opts.DiscountPct || s.AsOf.Before(c.at) || s.AsOf.Sub(c.at) >= 24*time.Hour
	for k, invalid := range requested {
		if previous, ok := c.known[k]; !ok || previous != invalid {
			refresh = true
			break
		}
	}
	if refresh {
		rates, missing, err := Generate(ctx, s, opts)
		if err != nil {
			return nil, nil, err
		}
		*c = Cache{at: s.AsOf, known: requested, rates: rates, missing: missing, discount: opts.DiscountPct}
	}
	return c.rates, c.missing, nil
}

func (k key) String() string {
	return strings.Join([]string{k.cloud, k.location, k.kind, k.class}, "/")
}

type quote struct {
	rate   float64
	source string
}
type catalog map[string]quote

// Conflicting meters, missing components and invalid prices stay unpriced.
func (c catalog) put(k string, rate float64, source string) {
	q := quote{rate, source}
	if old, ok := c[k]; ok && old != q || rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) || source == "" {
		q = quote{}
	}
	c[k] = q
}

type resolver struct {
	client    *http.Client
	now       time.Time
	aws       map[string]catalog
	azure     map[string]catalog
	gcp       catalog
	googleKey string
}

var location = regexp.MustCompile("^[a-z][a-z0-9-]{1,48}$")

func requestedClasses(s fleet.Snapshot) map[key]bool {
	requested := map[key]bool{}
	for _, r := range s.Resources {
		if r.Kind == "VM" && (r.State == "stopped" && r.Cloud != "azure" || r.State == "deallocated" && r.Cloud == "azure") {
			continue
		}
		k := key{r.Cloud, r.Location, r.Kind, r.Class}
		badSize := r.Kind == "Disk" && (r.GiB <= 0 || math.Trunc(r.GiB) != r.GiB)
		if r.Cloud == "azure" && r.Kind == "Disk" {
			if parts := azureDisk.FindStringSubmatch(r.Class); parts != nil {
				size, _ := strconv.Atoi(parts[3])
				badSize = badSize || float64(size) != r.GiB
			}
		}
		requested[k] = requested[k] || badSize
	}
	return requested
}

// Generate fetches each needed catalog once and reports unsupported keys.
// A failed provider request invalidates the result, including earlier pages.
func Generate(ctx context.Context, s fleet.Snapshot, opts Options) ([]fleet.SKU, []string, error) {
	if math.IsNaN(opts.DiscountPct) || opts.DiscountPct < 0 || opts.DiscountPct > 100 {
		return nil, nil, fmt.Errorf("discount must be between 0 and 100 percent")
	}
	s.Resources = slices.Clone(s.Resources)
	if err := s.Prepare(nil); err != nil {
		return nil, nil, err
	}
	c := resolver{now: time.Now().UTC(), client: &http.Client{Transport: opts.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		aws: map[string]catalog{}, azure: map[string]catalog{}, googleKey: opts.GoogleAPIKey}
	requested := requestedClasses(s)
	rates := []fleet.SKU{}
	var missing []string
	for k, badSize := range requested {
		var flat, gib float64
		var source string
		var err error
		if !badSize && location.MatchString(k.location) {
			switch k.cloud {
			case "aws":
				flat, gib, source, err = c.amazon(ctx, k)
			case "azure":
				flat, source, err = c.microsoft(ctx, k)
			case "gcp":
				flat, gib, source, err = c.google(ctx, k)
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s catalog: %w", k.cloud, err)
		}
		if source == "" || flat+gib <= 0 || math.IsInf(flat+gib, 0) {
			missing = append(missing, k.String())
			continue
		}
		rates = append(rates, fleet.SKU{Cloud: k.cloud, Location: k.location, Kind: k.kind, Class: k.class, Hourly: fleet.USD(flat), PerGiB: gib, Discount: opts.DiscountPct, Source: source + " retrieved " + c.now.Format(time.DateOnly)})
	}
	slices.Sort(missing)
	slices.SortFunc(rates, func(a, b fleet.SKU) int {
		return strings.Compare(key{a.Cloud, a.Location, a.Kind, a.Class}.String(), key{b.Cloud, b.Location, b.Kind, b.Class}.String())
	})
	if err := s.Prepare(rates); err != nil {
		return nil, nil, err
	}
	return rates, missing, nil
}

func (c *resolver) get(ctx context.Context, endpoint string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Host == "cloudbilling.googleapis.com" {
		if c.googleKey == "" {
			return nil, fmt.Errorf("set GOOGLE_CLOUD_BILLING_API_KEY to read the Compute Engine catalog")
		}
		req.Header.Set("X-Goog-Api-Key", c.googleKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s returned HTTP %d", req.URL.Host, resp.StatusCode)
	}
	return resp.Body, nil
}

func (c *resolver) page(ctx context.Context, endpoint string, dst any) error {
	body, err := c.get(ctx, endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, 32<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}
