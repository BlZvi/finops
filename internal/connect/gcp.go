package connect

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"cloud.google.com/go/compute/metadata"
	resourcemanager "cloud.google.com/go/resourcemanager/apiv3"
	"cloud.google.com/go/resourcemanager/apiv3/resourcemanagerpb"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/BlZvi/finops-dashboard/internal/core"
	gcpprov "github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

func gcpOptions(ctx context.Context, s Spec, resolve Resolver, depth int) ([]option.ClientOption, error) {
	switch s.Method {
	case "adc":
		return nil, nil
	case "service_account_key":
		if err := s.requireSecret("key_json"); err != nil {
			return nil, err
		}
		return []option.ClientOption{option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(s.Secret["key_json"]))}, nil
	case "impersonation":
		if err := s.require("target_service_account"); err != nil {
			return nil, err
		}
		var base []option.ClientOption
		if src := s.param("source"); src != "" {
			if resolve == nil || depth > 4 {
				return nil, fmt.Errorf("connection %s: cannot resolve source %s", s.Name, src)
			}
			ss, err := resolve(ctx, src)
			if err != nil {
				return nil, err
			}
			if base, err = gcpOptions(ctx, ss, resolve, depth+1); err != nil {
				return nil, err
			}
		}
		cfg := impersonate.CredentialsConfig{
			TargetPrincipal: s.param("target_service_account"),
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
		}
		if d := s.param("delegates"); d != "" {
			for _, x := range strings.Split(d, ",") {
				cfg.Delegates = append(cfg.Delegates, strings.TrimSpace(x))
			}
		}
		ts, err := impersonate.CredentialsTokenSource(ctx, cfg, base...)
		if err != nil {
			return nil, err
		}
		return []option.ClientOption{option.WithTokenSource(ts)}, nil
	case "workload_identity_federation":
		j := s.Secret["external_account_json"]
		if j == "" {
			j = s.param("external_account_json")
		}
		if j == "" {
			return nil, fmt.Errorf("connection %s: method %s requires external_account_json", s.Name, s.Method)
		}
		return []option.ClientOption{option.WithAuthCredentialsJSON(option.ExternalAccount, []byte(j))}, nil
	}
	return nil, fmt.Errorf("connection %s: unknown gcp method %s", s.Name, s.Method)
}

func buildGCP(ctx context.Context, s Spec, resolve Resolver) (*Result, error) {
	opts, err := gcpOptions(ctx, s, resolve, 0)
	if err != nil {
		return nil, err
	}
	table := s.param("billing_export_table")
	export := &gcpprov.Export{}
	if v := s.param("max_scan_gb"); v != "" {
		gb, err := strconv.ParseInt(v, 10, 32)
		if err != nil || gb <= 0 {
			return nil, fmt.Errorf("connection %s: max_scan_gb must be a positive whole number, got %q", s.Name, v)
		}
		export.MaxBytesBilled = gb << 30
	}
	res := &Result{Providers: map[string]core.CloudProvider{}}
	add := func(id, name string) {
		p := gcpprov.NewProviderWithOptions(id, opts, table)
		p.SetJobProject(s.param("job_project"))
		p.ShareExport(export)
		res.Providers[id] = p
		res.Accounts = append(res.Accounts, core.Account{ID: id, Name: name, Cloud: core.CloudGCP})
	}
	if !s.Discover {
		id := s.param("project_id")
		if id == "" && metadata.OnGCE() {
			id, _ = metadata.ProjectIDWithContext(ctx)
		}
		if id == "" {
			return nil, fmt.Errorf("connection %s: method %s requires project_id", s.Name, s.Method)
		}
		add(id, id)
		return res, nil
	}
	pc, err := resourcemanager.NewProjectsClient(ctx, opts...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = pc.Close() }()
	req := &resourcemanagerpb.SearchProjectsRequest{}
	if parent := s.param("parent"); parent != "" {
		req.Query = "parent:" + parent
	}
	it := pc.SearchProjects(ctx, req)
	for {
		p, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("connection %s: search projects: %w", s.Name, err)
		}
		if p.State != resourcemanagerpb.Project_ACTIVE {
			res.Warnings = append(res.Warnings, fmt.Sprintf("project %s skipped: state %s", p.ProjectId, p.State))
			continue
		}
		name := p.DisplayName
		if name == "" {
			name = p.ProjectId
		}
		add(p.ProjectId, name)
	}
	return res, nil
}
