package rules

import (
	"context"
	"fmt"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/budgets"
	btypes "github.com/aws/aws-sdk-go-v2/service/budgets/types"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/smithy-go"

	awsprov "github.com/BlZvi/finops-dashboard/internal/providers/aws"
)

type awsApplier struct {
	p    *awsprov.Provider
	acct string
	name string // finops-<rule>
	par  Params
}

func isNotFound(err error) bool {
	var ae smithy.APIError
	if asAPI(err, &ae) {
		c := ae.ErrorCode()
		return c == "NotFoundException" || c == "ResourceNotFoundException"
	}
	return false
}

func (a *awsApplier) budgetExists(ctx context.Context, c *budgets.Client) (bool, error) {
	_, err := c.DescribeBudget(ctx, &budgets.DescribeBudgetInput{AccountId: &a.acct, BudgetName: &a.name})
	if err == nil {
		return true, nil
	}
	if isNotFound(err) {
		return false, nil
	}
	return false, err
}

func (a *awsApplier) budgetDef() *btypes.Budget {
	unit := btypes.TimeUnitMonthly
	switch a.par.Period {
	case "quarterly":
		unit = btypes.TimeUnitQuarterly
	case "annually":
		unit = btypes.TimeUnitAnnually
	}
	return &btypes.Budget{
		BudgetName: &a.name, BudgetType: btypes.BudgetTypeCost, TimeUnit: unit,
		BudgetLimit: &btypes.Spend{Amount: aws.String(strconv.FormatFloat(a.par.Amount, 'f', 2, 64)), Unit: aws.String(a.par.Currency)},
	}
}

func (a *awsApplier) notifications() []btypes.NotificationWithSubscribers {
	var subs []btypes.Subscriber
	for _, e := range a.par.Emails {
		subs = append(subs, btypes.Subscriber{Address: aws.String(e), SubscriptionType: btypes.SubscriptionTypeEmail})
	}
	mk := func(t btypes.NotificationType, th float64) btypes.NotificationWithSubscribers {
		return btypes.NotificationWithSubscribers{
			Notification: &btypes.Notification{NotificationType: t, ComparisonOperator: btypes.ComparisonOperatorGreaterThan,
				Threshold: th, ThresholdType: btypes.ThresholdTypePercentage},
			Subscribers: subs,
		}
	}
	var out []btypes.NotificationWithSubscribers
	if len(subs) == 0 {
		return nil // AWS requires at least one subscriber per notification
	}
	for _, th := range a.par.Thresholds {
		out = append(out, mk(btypes.NotificationTypeActual, th))
	}
	if a.par.ForecastThreshold > 0 {
		out = append(out, mk(btypes.NotificationTypeForecasted, a.par.ForecastThreshold))
	}
	return out
}

func (a *awsApplier) Plan(ctx context.Context, kind string) (string, error) {
	switch kind {
	case KindBudget:
		ok, err := a.budgetExists(ctx, budgets.NewFromConfig(a.p.Config()))
		return updateOrCreate(ok), err
	case KindAnomalyMon:
		arn, err := a.findMonitor(ctx, costexplorer.NewFromConfig(a.p.Config()))
		return updateOrCreate(arn != ""), err
	}
	return "create", nil
}

func updateOrCreate(exists bool) string {
	if exists {
		return "update"
	}
	return "create"
}

func (a *awsApplier) ApplyBudget(ctx context.Context) (string, error) {
	c := budgets.NewFromConfig(a.p.Config())
	ok, err := a.budgetExists(ctx, c)
	if err != nil {
		return "", err
	}
	if !ok {
		_, err = c.CreateBudget(ctx, &budgets.CreateBudgetInput{AccountId: &a.acct, Budget: a.budgetDef(),
			NotificationsWithSubscribers: a.notifications(),
			ResourceTags:                 []btypes.ResourceTag{{Key: aws.String(ManagedByTag), Value: aws.String(ManagedByValue)}}})
		return a.name, err
	}
	if _, err := c.UpdateBudget(ctx, &budgets.UpdateBudgetInput{AccountId: &a.acct, NewBudget: a.budgetDef()}); err != nil {
		return "", err
	}
	// Reconcile notifications: replace existing set.
	existing, err := c.DescribeNotificationsForBudget(ctx, &budgets.DescribeNotificationsForBudgetInput{AccountId: &a.acct, BudgetName: &a.name})
	if err != nil {
		return "", err
	}
	for _, n := range existing.Notifications {
		n := n
		if _, err := c.DeleteNotification(ctx, &budgets.DeleteNotificationInput{AccountId: &a.acct, BudgetName: &a.name, Notification: &n}); err != nil {
			return "", err
		}
	}
	for _, n := range a.notifications() {
		if _, err := c.CreateNotification(ctx, &budgets.CreateNotificationInput{AccountId: &a.acct, BudgetName: &a.name,
			Notification: n.Notification, Subscribers: n.Subscribers}); err != nil {
			return "", err
		}
	}
	return a.name, nil
}

func (a *awsApplier) findMonitor(ctx context.Context, c *costexplorer.Client) (string, error) {
	in := &costexplorer.GetAnomalyMonitorsInput{}
	for {
		out, err := c.GetAnomalyMonitors(ctx, in)
		if err != nil {
			return "", err
		}
		for _, m := range out.AnomalyMonitors {
			if aws.ToString(m.MonitorName) == a.name {
				return aws.ToString(m.MonitorArn), nil
			}
		}
		if out.NextPageToken == nil {
			return "", nil
		}
		in.NextPageToken = out.NextPageToken
	}
}

func (a *awsApplier) findSubscription(ctx context.Context, c *costexplorer.Client, monitorArn string) (string, error) {
	out, err := c.GetAnomalySubscriptions(ctx, &costexplorer.GetAnomalySubscriptionsInput{MonitorArn: &monitorArn})
	if err != nil {
		return "", err
	}
	for _, s := range out.AnomalySubscriptions {
		if aws.ToString(s.SubscriptionName) == a.name {
			return aws.ToString(s.SubscriptionArn), nil
		}
	}
	return "", nil
}

func (a *awsApplier) ApplyAnomaly(ctx context.Context) (string, error) {
	c := costexplorer.NewFromConfig(a.p.Config())
	tags := []cetypes.ResourceTag{{Key: aws.String(ManagedByTag), Value: aws.String(ManagedByValue)}}
	arn, err := a.findMonitor(ctx, c)
	if err != nil {
		return "", err
	}
	if arn == "" {
		out, err := c.CreateAnomalyMonitor(ctx, &costexplorer.CreateAnomalyMonitorInput{
			AnomalyMonitor: &cetypes.AnomalyMonitor{MonitorName: &a.name, MonitorType: cetypes.MonitorTypeDimensional,
				MonitorDimension: cetypes.MonitorDimensionService},
			ResourceTags: tags})
		if err != nil {
			return "", err
		}
		arn = aws.ToString(out.MonitorArn)
	}
	var subs []cetypes.Subscriber
	for _, e := range a.par.Emails {
		subs = append(subs, cetypes.Subscriber{Address: aws.String(e), Type: cetypes.SubscriberTypeEmail})
	}
	expr := &cetypes.Expression{Dimensions: &cetypes.DimensionValues{
		Key:          cetypes.Dimension("ANOMALY_TOTAL_IMPACT_ABSOLUTE"),
		MatchOptions: []cetypes.MatchOption{cetypes.MatchOptionGreaterThanOrEqual},
		Values:       []string{strconv.FormatFloat(a.par.MinImpact, 'f', -1, 64)}}}
	if len(subs) == 0 {
		return arn, fmt.Errorf("anomaly_monitor on aws requires params.emails")
	}
	subArn, err := a.findSubscription(ctx, c, arn)
	if err != nil {
		return "", err
	}
	if subArn == "" {
		_, err = c.CreateAnomalySubscription(ctx, &costexplorer.CreateAnomalySubscriptionInput{
			AnomalySubscription: &cetypes.AnomalySubscription{SubscriptionName: &a.name, MonitorArnList: []string{arn},
				Subscribers: subs, Frequency: cetypes.AnomalySubscriptionFrequencyDaily, ThresholdExpression: expr},
			ResourceTags: tags})
	} else {
		_, err = c.UpdateAnomalySubscription(ctx, &costexplorer.UpdateAnomalySubscriptionInput{
			SubscriptionArn: &subArn, Subscribers: subs, Frequency: cetypes.AnomalySubscriptionFrequencyDaily,
			ThresholdExpression: expr, MonitorArnList: []string{arn}})
	}
	return arn, err
}

func (a *awsApplier) Delete(ctx context.Context, kind string) error {
	switch kind {
	case KindBudget:
		_, err := budgets.NewFromConfig(a.p.Config()).DeleteBudget(ctx, &budgets.DeleteBudgetInput{AccountId: &a.acct, BudgetName: &a.name})
		if isNotFound(err) {
			return nil
		}
		return err
	case KindAnomalyMon:
		c := costexplorer.NewFromConfig(a.p.Config())
		arn, err := a.findMonitor(ctx, c)
		if err != nil || arn == "" {
			return err
		}
		if sub, err := a.findSubscription(ctx, c, arn); err != nil {
			return err
		} else if sub != "" {
			if _, err := c.DeleteAnomalySubscription(ctx, &costexplorer.DeleteAnomalySubscriptionInput{SubscriptionArn: &sub}); err != nil {
				return err
			}
		}
		_, err = c.DeleteAnomalyMonitor(ctx, &costexplorer.DeleteAnomalyMonitorInput{MonitorArn: &arn})
		return err
	}
	return nil
}
