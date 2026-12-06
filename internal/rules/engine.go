package rules

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/robfig/cron/v3"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	awsprov "github.com/BlZvi/finops-dashboard/internal/providers/aws"
	azprov "github.com/BlZvi/finops-dashboard/internal/providers/azure"
	gcpprov "github.com/BlZvi/finops-dashboard/internal/providers/gcp"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// Engine applies rules.
type Engine struct {
	Store    *store.Store
	Notifier *notify.Notifier
}

type applier interface {
	Plan(ctx context.Context, kind string) (string, error)
	Delete(ctx context.Context, kind string) error
}

// provider resolves the write provider for an account.
func (e *Engine) provider(ctx context.Context, a store.Account) (core.CloudProvider, error) {
	c, err := e.Store.GetConnectionByID(ctx, a.WriteConnectionID)
	if err != nil {
		return nil, err
	}
	spec, err := connect.FromStore(c)
	if err != nil {
		return nil, err
	}
	res, err := connect.Build(ctx, spec, connect.StoreResolver(e.Store))
	if err != nil {
		return nil, err
	}
	p, ok := res.Providers[a.ID]
	if !ok {
		return nil, fmt.Errorf("write connection %s does not reach account %s", c.Name, a.ID)
	}
	return p, nil
}

func newApplier(p core.CloudProvider, acct string, rule store.Rule, par Params) (applier, error) {
	name := ResourceName(rule.Name)
	switch x := p.(type) {
	case *awsprov.Provider:
		return &awsApplier{x, acct, name, par}, nil
	case *azprov.Provider:
		return &azureApplier{x, acct, name, par}, nil
	case *gcpprov.Provider:
		return &gcpApplier{x, acct, name, par}, nil
	}
	return nil, fmt.Errorf("unsupported provider %T", p)
}

// Plan returns per-account actions without writing anything.
func (e *Engine) Plan(ctx context.Context, rule store.Rule) ([]PlanRow, error) {
	par, err := ParseParams(rule)
	if err != nil {
		return nil, err
	}
	t, err := ParseTarget(rule)
	if err != nil {
		return nil, err
	}
	all, err := e.Store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	return BuildPlan(t, all, func(a store.Account) (string, string) {
		if rule.Kind == KindReportExport {
			return "write report", "schedule " + par.Schedule
		}
		if a.Cloud == "gcp" && rule.Kind == KindAnomalyMon {
			return StatusAppManaged, "collector-side detection"
		}
		p, err := e.provider(ctx, a)
		if err != nil {
			return "error", err.Error()
		}
		ap, err := newApplier(p, a.ID, rule, par)
		if err != nil {
			return "error", err.Error()
		}
		act, err := ap.Plan(ctx, rule.Kind)
		if err != nil {
			return "error", err.Error()
		}
		return act, ""
	}), nil
}

// Apply upserts the rule and applies it to every matching writable account.
func (e *Engine) Apply(ctx context.Context, rule store.Rule) ([]PlanRow, error) {
	rule, err := e.Store.UpsertRule(ctx, rule)
	if err != nil {
		return nil, err
	}
	return e.reconcile(ctx, rule)
}

// ErrLocked means another instance is already reconciling this rule.
var ErrLocked = errors.New("rule is being reconciled by another instance")

func (e *Engine) reconcile(ctx context.Context, rule store.Rule) ([]PlanRow, error) {
	unlock, ok, err := e.Store.TryLock(ctx, "rule:"+rule.Name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%s: %w", rule.Name, ErrLocked)
	}
	defer unlock()
	par, err := ParseParams(rule)
	if err != nil {
		return nil, err
	}
	t, err := ParseTarget(rule)
	if err != nil {
		return nil, err
	}
	all, err := e.Store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	writable, skipped := t.Match(all)
	var rows []PlanRow
	for _, a := range skipped {
		rows = append(rows, PlanRow{a.Cloud, a.ID, SkipNoWrite, ""})
	}
	matched := map[string]bool{}
	for _, a := range writable {
		matched[a.Cloud+"/"+a.ID] = true
		ext, status, aerr := e.applyOne(ctx, rule, par, a)
		row := PlanRow{Cloud: a.Cloud, AccountID: a.ID, Action: status}
		app := store.Application{RuleID: rule.ID, Cloud: a.Cloud, AccountID: a.ID, ExternalID: ext, Status: status}
		if aerr != nil {
			row.Action, row.Detail = "error", aerr.Error()
			app.Status, app.Error = "error", aerr.Error()
			e.Notifier.Send(ctx, notify.Event{Type: notify.RuleFailed, Severity: "error", Cloud: a.Cloud, AccountID: a.ID,
				Title: "Rule failed: " + rule.Name, Text: aerr.Error()})
		} else if rule.Kind != KindReportExport {
			e.Notifier.Send(ctx, notify.Event{Type: notify.RuleApplied, Cloud: a.Cloud, AccountID: a.ID,
				Title: "Rule applied: " + rule.Name, Text: fmt.Sprintf("%s %s", rule.Kind, status)})
		}
		if err := e.Store.SaveApplication(ctx, app); err != nil {
			log.Printf("rules: save application: %v", err)
		}
		rows = append(rows, row)
	}
	// Applications for accounts no longer targeted: delete their resources.
	apps, _ := e.Store.ListApplications(ctx, rule.ID)
	for _, app := range apps {
		if matched[app.Cloud+"/"+app.AccountID] {
			continue
		}
		if err := e.removeApplication(ctx, rule, par, app, all); err != nil {
			rows = append(rows, PlanRow{app.Cloud, app.AccountID, "error", "remove: " + err.Error()})
		} else {
			rows = append(rows, PlanRow{app.Cloud, app.AccountID, "removed", ""})
		}
	}
	return rows, nil
}

func (e *Engine) applyOne(ctx context.Context, rule store.Rule, par Params, a store.Account) (ext, status string, err error) {
	if rule.Kind == KindAnomalyMon && a.Cloud == "gcp" {
		return "", StatusAppManaged, nil
	}
	p, err := e.provider(ctx, a)
	if err != nil {
		return "", "", err
	}
	if rule.Kind == KindReportExport {
		ext, err = e.runReport(ctx, rule, par, a, p)
		return ext, StatusApplied, err
	}
	ap, err := newApplier(p, a.ID, rule, par)
	if err != nil {
		return "", "", err
	}
	switch rule.Kind {
	case KindBudget:
		switch x := ap.(type) {
		case *awsApplier:
			ext, err = x.ApplyBudget(ctx)
		case *azureApplier:
			ext, err = x.ApplyBudget(ctx)
		case *gcpApplier:
			ext, err = x.ApplyBudget(ctx)
		}
	case KindAnomalyMon:
		switch x := ap.(type) {
		case *awsApplier:
			ext, err = x.ApplyAnomaly(ctx)
		case *azureApplier:
			ext, err = x.ApplyAnomaly(ctx)
			if err != nil {
				// e.g. CSP offers reject InsightAlert: fall back to app-managed detection.
				return "", StatusUnsupported, fmt.Errorf("azure anomaly alert unsupported, using app-managed detection: %w", err)
			}
		}
	}
	return ext, StatusApplied, err
}

func (e *Engine) runReport(ctx context.Context, rule store.Rule, par Params, a store.Account, p core.CloudProvider) (string, error) {
	files, err := RenderReport(ctx, p, core.Account{ID: a.ID, Name: a.Name, Cloud: core.Cloud(a.Cloud)}, par.Formats)
	if err != nil {
		return "", err
	}
	dests, err := UploadReport(ctx, p, par, core.Account{ID: a.ID, Name: a.Name, Cloud: core.Cloud(a.Cloud)}, files)
	if err != nil {
		return "", err
	}
	first := ""
	if len(dests) > 0 {
		first = dests[0]
	}
	e.Notifier.Send(ctx, notify.Event{Type: notify.ReportWritten, Cloud: a.Cloud, AccountID: a.ID,
		Title: "Report written: " + rule.Name, Text: fmt.Sprintf("%v", dests), Data: map[string]any{"destinations": dests}})
	return first, nil
}

func (e *Engine) removeApplication(ctx context.Context, rule store.Rule, par Params, app store.Application, all []store.Account) error {
	if rule.Kind == KindReportExport || app.Status == StatusAppManaged || app.Status == StatusUnsupported {
		return e.Store.DeleteApplication(ctx, app.RuleID, app.Cloud, app.AccountID)
	}
	for _, a := range all {
		if a.Cloud == app.Cloud && a.ID == app.AccountID && a.WriteConnectionID != "" {
			p, err := e.provider(ctx, a)
			if err != nil {
				return err
			}
			ap, err := newApplier(p, a.ID, rule, par)
			if err != nil {
				return err
			}
			if err := ap.Delete(ctx, rule.Kind); err != nil {
				return err
			}
			break
		}
	}
	return e.Store.DeleteApplication(ctx, app.RuleID, app.Cloud, app.AccountID)
}

// Remove deletes cloud resources first, then the rule.
func (e *Engine) Remove(ctx context.Context, name string) error {
	rule, err := e.Store.GetRule(ctx, name)
	if err != nil {
		return err
	}
	par, err := ParseParams(rule)
	if err != nil {
		return err
	}
	all, _ := e.Store.ListAccounts(ctx)
	apps, err := e.Store.ListApplications(ctx, rule.ID)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if err := e.removeApplication(ctx, rule, par, app, all); err != nil {
			return fmt.Errorf("remove %s/%s: %w (rule kept)", app.Cloud, app.AccountID, err)
		}
	}
	return e.Store.DeleteRule(ctx, name)
}

// RunReport executes a report_export rule immediately.
func (e *Engine) RunReport(ctx context.Context, name string) ([]PlanRow, error) {
	rule, err := e.Store.GetRule(ctx, name)
	if err != nil {
		return nil, err
	}
	if rule.Kind != KindReportExport {
		return nil, fmt.Errorf("rule %s is %s, not report_export", name, rule.Kind)
	}
	return e.reconcile(ctx, rule)
}

// Reconcile re-applies every enabled non-report rule and removes resources of disabled rules.
func (e *Engine) Reconcile(ctx context.Context) {
	rs, err := e.Store.ListRules(ctx)
	if err != nil {
		log.Printf("rules: list: %v", err)
		return
	}
	for _, r := range rs {
		if r.Kind == KindReportExport && r.Enabled {
			continue
		}
		if !r.Enabled {
			par, _ := ParseParams(r)
			all, _ := e.Store.ListAccounts(ctx)
			apps, _ := e.Store.ListApplications(ctx, r.ID)
			for _, app := range apps {
				if err := e.removeApplication(ctx, r, par, app, all); err != nil {
					log.Printf("rules: remove %s %s/%s: %v", r.Name, app.Cloud, app.AccountID, err)
				}
			}
			continue
		}
		if _, err := e.reconcile(ctx, r); err != nil && !errors.Is(err, ErrLocked) {
			log.Printf("rules: reconcile %s: %v", r.Name, err)
		}
	}
}

// ScheduleReports registers cron jobs for enabled report_export rules.
func (e *Engine) ScheduleReports(ctx context.Context, c *cron.Cron) error {
	rs, err := e.Store.ListRules(ctx)
	if err != nil {
		return err
	}
	for _, r := range rs {
		if r.Kind != KindReportExport || !r.Enabled {
			continue
		}
		par, err := ParseParams(r)
		if err != nil {
			log.Printf("rules: %v", err)
			continue
		}
		name := r.Name
		if _, err := c.AddFunc(par.Schedule, func() {
			if _, err := e.RunReport(ctx, name); err != nil && !errors.Is(err, ErrLocked) {
				log.Printf("rules: report %s: %v", name, err)
			}
		}); err != nil {
			log.Printf("rules: report %s schedule %q: %v", name, par.Schedule, err)
		}
	}
	return nil
}
