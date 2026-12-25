// Package connect turns connection specs into authenticated cloud providers.
package connect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/secrets"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Spec describes one connection. Params are not secret; Secret values are sealed at rest.
type Spec struct {
	Cloud    core.Cloud
	Name     string
	Method   string
	Mode     string // read | write
	Params   map[string]string
	Secret   map[string]string
	Discover bool
	Regions  []string
	Worker   string // run on this `finops serve --worker` instance; "" = default instance
}

// SpecFile is the config-file form of a Spec. Secret values must be env:VAR or file:/path.
type SpecFile struct {
	Cloud    string            `toml:"cloud" yaml:"cloud" json:"cloud"`
	Name     string            `toml:"name" yaml:"name" json:"name"`
	Method   string            `toml:"method" yaml:"method" json:"method"`
	Mode     string            `toml:"mode" yaml:"mode" json:"mode"`
	Params   map[string]string `toml:"params" yaml:"params" json:"params"`
	Secret   map[string]string `toml:"secret" yaml:"secret" json:"secret"`
	Discover bool              `toml:"discover" yaml:"discover" json:"discover"`
	Regions  []string          `toml:"regions" yaml:"regions" json:"regions"`
	Worker   string            `toml:"worker" yaml:"worker" json:"worker"`
}

// Resolver loads another connection by name (for `source`).
type Resolver func(ctx context.Context, name string) (Spec, error)

// Result is the outcome of Build.
type Result struct {
	Providers map[string]core.CloudProvider // by account ID
	Accounts  []core.Account
	Warnings  []string // e.g. member accounts that could not be assumed
}

func (s Spec) param(k string) string { return s.Params[k] }

func (s Spec) require(keys ...string) error {
	for _, k := range keys {
		if s.Params[k] == "" {
			return fmt.Errorf("connection %s: method %s requires %s", s.Name, s.Method, k)
		}
	}
	return nil
}

func (s Spec) requireSecret(keys ...string) error {
	for _, k := range keys {
		if s.Secret[k] == "" {
			return fmt.Errorf("connection %s: method %s requires %s", s.Name, s.Method, k)
		}
	}
	return nil
}

// Resolve validates the file form and resolves env:/file: secret references.
func (f SpecFile) Resolve() (Spec, error) {
	s := Spec{Cloud: core.Cloud(f.Cloud), Name: f.Name, Method: f.Method, Mode: f.Mode,
		Params: f.Params, Discover: f.Discover, Regions: f.Regions, Worker: f.Worker, Secret: map[string]string{}}
	if s.Mode == "" {
		s.Mode = "read"
	}
	if s.Name == "" || s.Method == "" {
		return s, fmt.Errorf("connection requires name and method")
	}
	switch s.Cloud {
	case core.CloudAWS, core.CloudAzure, core.CloudGCP:
	default:
		return s, fmt.Errorf("connection %s: invalid cloud %q", s.Name, f.Cloud)
	}
	if s.Mode != "read" && s.Mode != "write" {
		return s, fmt.Errorf("connection %s: invalid mode %q", s.Name, s.Mode)
	}
	if s.Mode == "write" && s.Worker != "" {
		return s, fmt.Errorf("connection %s: write connections cannot set worker (rules run on the default instance)", s.Name)
	}
	if mode := s.param("billing_mode"); mode != "" {
		if mode != core.AllocationUsage || s.Mode != "read" {
			return s, fmt.Errorf("connection %s: billing_mode must be allocation on a read connection", s.Name)
		}
		if _, err := core.Keys(s.Params); err != nil {
			return s, err
		}
	}
	for k, v := range f.Secret {
		switch {
		case strings.HasPrefix(v, "env:"):
			val := os.Getenv(strings.TrimPrefix(v, "env:"))
			if val == "" {
				return s, fmt.Errorf("connection %s: secret %s: env %s is empty", s.Name, k, strings.TrimPrefix(v, "env:"))
			}
			s.Secret[k] = val
		case strings.HasPrefix(v, "file:"):
			b, err := os.ReadFile(strings.TrimPrefix(v, "file:"))
			if err != nil {
				return s, fmt.Errorf("connection %s: secret %s: %w", s.Name, k, err)
			}
			s.Secret[k] = strings.TrimSpace(string(b))
		default:
			return s, fmt.Errorf("secret values must use the env: or file: prefix")
		}
	}
	return s, nil
}

type storedSpec struct {
	Params  map[string]string `json:"params,omitempty"`
	Regions []string          `json:"regions,omitempty"`
}

// ToStore converts a Spec to a store row, sealing secrets.
func ToStore(s Spec) (store.Connection, error) {
	spec, _ := json.Marshal(storedSpec{Params: s.Params, Regions: s.Regions})
	c := store.Connection{ID: uuid.NewString(), Cloud: string(s.Cloud), Name: s.Name, Method: s.Method,
		Mode: s.Mode, Spec: spec, Worker: s.Worker, Discover: s.Discover, Enabled: true}
	if len(s.Secret) > 0 {
		b, _ := json.Marshal(s.Secret)
		sealed, err := secrets.Seal(b)
		if err != nil {
			return c, err
		}
		c.Secret = sealed
	}
	return c, nil
}

// FromStore converts a stored row back to a Spec, opening secrets.
func FromStore(c store.Connection) (Spec, error) {
	var ss storedSpec
	if err := json.Unmarshal(c.Spec, &ss); err != nil {
		return Spec{}, err
	}
	s := Spec{Cloud: core.Cloud(c.Cloud), Name: c.Name, Method: c.Method, Mode: c.Mode,
		Params: ss.Params, Regions: ss.Regions, Worker: c.Worker, Discover: c.Discover, Secret: map[string]string{}}
	if s.Params == nil {
		s.Params = map[string]string{}
	}
	if c.Secret != "" {
		b, err := secrets.Open(c.Secret)
		if err != nil {
			return s, err
		}
		if err := json.Unmarshal(b, &s.Secret); err != nil {
			return s, err
		}
	}
	return s, nil
}

// StoreResolver resolves `source` connections from the store.
func StoreResolver(st *store.Store) Resolver {
	return func(ctx context.Context, name string) (Spec, error) {
		c, err := st.GetConnection(ctx, name)
		if err != nil {
			return Spec{}, fmt.Errorf("source connection %s: %w", name, err)
		}
		return FromStore(c)
	}
}

// Build is the single factory for providers from a spec.
func Build(ctx context.Context, s Spec, resolve Resolver) (*Result, error) {
	if s.Params == nil {
		s.Params = map[string]string{}
	}
	if s.Secret == nil {
		s.Secret = map[string]string{}
	}
	switch s.Cloud {
	case core.CloudAWS:
		return buildAWS(ctx, s, resolve)
	case core.CloudAzure:
		return buildAzure(ctx, s)
	case core.CloudGCP:
		return buildGCP(ctx, s, resolve)
	}
	return nil, fmt.Errorf("connection %s: invalid cloud %q", s.Name, s.Cloud)
}
