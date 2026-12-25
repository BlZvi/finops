package rules

import (
	"context"
	"fmt"
	"math"

	billing "cloud.google.com/go/billing/apiv1"
	"cloud.google.com/go/billing/apiv1/billingpb"
	budgets "cloud.google.com/go/billing/budgets/apiv1"
	"cloud.google.com/go/billing/budgets/apiv1/budgetspb"
	"google.golang.org/api/iterator"
	"google.golang.org/genproto/googleapis/type/money"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	gcpprov "github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

type gcpApplier struct {
	p    *gcpprov.Provider
	acct string // project id
	name string
	par  Params
}

func (a *gcpApplier) billingAccount(ctx context.Context) (string, error) {
	bc, err := billing.NewCloudBillingClient(ctx, a.p.Options()...)
	if err != nil {
		return "", err
	}
	defer func() { _ = bc.Close() }()
	info, err := bc.GetProjectBillingInfo(ctx, &billingpb.GetProjectBillingInfoRequest{Name: "projects/" + a.acct})
	if err != nil {
		return "", err
	}
	if !info.BillingEnabled {
		return "", fmt.Errorf("project %s has billing disabled", a.acct)
	}
	return info.BillingAccountName, nil
}

func (a *gcpApplier) find(ctx context.Context, c *budgets.BudgetClient, parent string) (*budgetspb.Budget, error) {
	it := c.ListBudgets(ctx, &budgetspb.ListBudgetsRequest{Parent: parent})
	for {
		b, err := it.Next()
		if err == iterator.Done {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if b.DisplayName == a.name {
			return b, nil
		}
	}
}

func (a *gcpApplier) Plan(ctx context.Context, kind string) (string, error) {
	if kind != KindBudget {
		return "create", nil
	}
	parent, err := a.billingAccount(ctx)
	if err != nil {
		return "", err
	}
	c, err := budgets.NewBudgetClient(ctx, a.p.Options()...)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	b, err := a.find(ctx, c, parent)
	return updateOrCreate(b != nil), err
}

func (a *gcpApplier) def(num string) *budgetspb.Budget {
	units := int64(math.Floor(a.par.Amount))
	nanos := int32(math.Round((a.par.Amount - float64(units)) * 1e9))
	b := &budgetspb.Budget{
		DisplayName:  a.name,
		BudgetFilter: &budgetspb.Filter{Projects: []string{"projects/" + num}},
		Amount: &budgetspb.BudgetAmount{BudgetAmount: &budgetspb.BudgetAmount_SpecifiedAmount{
			SpecifiedAmount: &money.Money{CurrencyCode: a.par.Currency, Units: units, Nanos: nanos}}},
	}
	for _, t := range a.par.Thresholds {
		b.ThresholdRules = append(b.ThresholdRules, &budgetspb.ThresholdRule{ThresholdPercent: t / 100, SpendBasis: budgetspb.ThresholdRule_CURRENT_SPEND})
	}
	if a.par.ForecastThreshold > 0 {
		b.ThresholdRules = append(b.ThresholdRules, &budgetspb.ThresholdRule{ThresholdPercent: a.par.ForecastThreshold / 100, SpendBasis: budgetspb.ThresholdRule_FORECASTED_SPEND})
	}
	if a.par.PubsubTopic != "" {
		b.NotificationsRule = &budgetspb.NotificationsRule{PubsubTopic: a.par.PubsubTopic, SchemaVersion: "1.0"}
	}
	return b
}

func (a *gcpApplier) ApplyBudget(ctx context.Context) (string, error) {
	parent, err := a.billingAccount(ctx)
	if err != nil {
		return "", err
	}
	num := a.p.ProjectNumber(ctx, a.acct)
	if num == "" {
		return "", fmt.Errorf("cannot resolve project number for %s", a.acct)
	}
	c, err := budgets.NewBudgetClient(ctx, a.p.Options()...)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	existing, err := a.find(ctx, c, parent)
	if err != nil {
		return "", err
	}
	want := a.def(num)
	if existing == nil {
		out, err := c.CreateBudget(ctx, &budgetspb.CreateBudgetRequest{Parent: parent, Budget: want})
		if err != nil {
			return "", err
		}
		return out.Name, nil
	}
	want.Name, want.Etag = existing.Name, existing.Etag
	out, err := c.UpdateBudget(ctx, &budgetspb.UpdateBudgetRequest{Budget: want,
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"amount", "threshold_rules", "budget_filter", "notifications_rule"}}})
	if err != nil {
		return "", err
	}
	return out.Name, nil
}

func (a *gcpApplier) Delete(ctx context.Context, kind string) error {
	if kind != KindBudget {
		return nil
	}
	parent, err := a.billingAccount(ctx)
	if err != nil {
		return err
	}
	c, err := budgets.NewBudgetClient(ctx, a.p.Options()...)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	b, err := a.find(ctx, c, parent)
	if err != nil || b == nil {
		return err
	}
	return c.DeleteBudget(ctx, &budgetspb.DeleteBudgetRequest{Name: b.Name})
}
