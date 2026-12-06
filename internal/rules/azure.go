package rules

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/consumption/armconsumption"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	azprov "github.com/BlZvi/finops-dashboard/internal/providers/azure"
)

type azureApplier struct {
	p    *azprov.Provider
	acct string
	name string
	par  Params
}

func (a *azureApplier) scope() string { return "/subscriptions/" + a.acct }

func azNotFound(err error) bool {
	var re *azcore.ResponseError
	return errors.As(err, &re) && re.StatusCode == http.StatusNotFound
}

func ptr[T any](v T) *T { return &v }

func (a *azureApplier) Plan(ctx context.Context, kind string) (string, error) {
	switch kind {
	case KindBudget:
		c, err := armconsumption.NewBudgetsClient(a.p.Credential(), nil)
		if err != nil {
			return "", err
		}
		_, err = c.Get(ctx, a.scope(), a.name, nil)
		if azNotFound(err) {
			return "create", nil
		}
		return updateOrCreate(err == nil), err
	case KindAnomalyMon:
		c, err := armcostmanagement.NewScheduledActionsClient(a.p.Credential(), nil)
		if err != nil {
			return "", err
		}
		_, err = c.GetByScope(ctx, a.scope(), a.name, nil)
		if azNotFound(err) {
			return "create", nil
		}
		return updateOrCreate(err == nil), err
	}
	return "create", nil
}

func (a *azureApplier) ApplyBudget(ctx context.Context) (string, error) {
	c, err := armconsumption.NewBudgetsClient(a.p.Credential(), nil)
	if err != nil {
		return "", err
	}
	if len(a.par.Emails) == 0 {
		return "", fmt.Errorf("azure budget requires params.emails (contact emails)")
	}
	grain := armconsumption.TimeGrainTypeMonthly
	switch a.par.Period {
	case "quarterly":
		grain = armconsumption.TimeGrainTypeQuarterly
	case "annually":
		grain = armconsumption.TimeGrainTypeAnnually
	}
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	notes := map[string]*armconsumption.Notification{}
	emails := make([]*string, 0, len(a.par.Emails))
	for _, e := range a.par.Emails {
		emails = append(emails, ptr(e))
	}
	for _, t := range a.par.Thresholds {
		notes[fmt.Sprintf("Actual_GreaterThan_%g", t)] = &armconsumption.Notification{
			Enabled: ptr(true), Operator: ptr(armconsumption.OperatorTypeGreaterThan), Threshold: ptr(t),
			ContactEmails: emails, ThresholdType: ptr(armconsumption.ThresholdTypeActual)}
	}
	if a.par.ForecastThreshold > 0 {
		notes[fmt.Sprintf("Forecasted_GreaterThan_%g", a.par.ForecastThreshold)] = &armconsumption.Notification{
			Enabled: ptr(true), Operator: ptr(armconsumption.OperatorTypeGreaterThan), Threshold: ptr(a.par.ForecastThreshold),
			ContactEmails: emails, ThresholdType: ptr(armconsumption.ThresholdTypeForecasted)}
	}
	_, err = c.CreateOrUpdate(ctx, a.scope(), a.name, armconsumption.Budget{Properties: &armconsumption.BudgetProperties{
		Amount: ptr(a.par.Amount), Category: ptr(armconsumption.CategoryTypeCost), TimeGrain: ptr(grain),
		TimePeriod:    &armconsumption.BudgetTimePeriod{StartDate: &start, EndDate: ptr(start.AddDate(10, 0, 0))},
		Notifications: notes}}, nil)
	return a.scope() + "/providers/Microsoft.Consumption/budgets/" + a.name, err
}

func (a *azureApplier) ApplyAnomaly(ctx context.Context) (string, error) {
	c, err := armcostmanagement.NewScheduledActionsClient(a.p.Credential(), nil)
	if err != nil {
		return "", err
	}
	if len(a.par.Emails) == 0 {
		return "", fmt.Errorf("azure anomaly_monitor requires params.emails")
	}
	to := make([]*string, 0, len(a.par.Emails))
	for _, e := range a.par.Emails {
		to = append(to, ptr(e))
	}
	now := time.Now().UTC()
	_, err = c.CreateOrUpdateByScope(ctx, a.scope(), a.name, armcostmanagement.ScheduledAction{
		Kind: ptr(armcostmanagement.ScheduledActionKindInsightAlert),
		Properties: &armcostmanagement.ScheduledActionProperties{
			DisplayName:       ptr(a.name),
			Status:            ptr(armcostmanagement.ScheduledActionStatusEnabled),
			ViewID:            ptr(a.scope() + "/providers/Microsoft.CostManagement/views/ms:DailyAnomalyByResourceGroup"),
			Notification:      &armcostmanagement.NotificationProperties{To: to, Subject: ptr("Cost anomaly detected: " + a.name)},
			NotificationEmail: ptr(a.par.Emails[0]),
			Schedule: &armcostmanagement.ScheduleProperties{
				Frequency: ptr(armcostmanagement.ScheduleFrequencyDaily),
				StartDate: &now, EndDate: ptr(now.AddDate(1, 0, 0))},
		}}, nil)
	return a.scope() + "/providers/Microsoft.CostManagement/scheduledActions/" + a.name, err
}

func (a *azureApplier) Delete(ctx context.Context, kind string) error {
	switch kind {
	case KindBudget:
		c, err := armconsumption.NewBudgetsClient(a.p.Credential(), nil)
		if err != nil {
			return err
		}
		_, err = c.Delete(ctx, a.scope(), a.name, nil)
		if azNotFound(err) {
			return nil
		}
		return err
	case KindAnomalyMon:
		c, err := armcostmanagement.NewScheduledActionsClient(a.p.Credential(), nil)
		if err != nil {
			return err
		}
		_, err = c.DeleteByScope(ctx, a.scope(), a.name, nil)
		if azNotFound(err) {
			return nil
		}
		return err
	}
	return nil
}
