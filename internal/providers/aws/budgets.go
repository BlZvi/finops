package aws

import (
	"context"
	"fmt"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/budgets"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// GetBudgets retrieves all AWS Budgets for an account.
func (p *Provider) GetBudgets(ctx context.Context, accountID string) ([]core.Budget, error) {
	client := budgets.NewFromConfig(p.cfg)

	input := &budgets.DescribeBudgetsInput{
		AccountId: aws.String(accountID),
	}

	result, err := client.DescribeBudgets(ctx, input)
	if err != nil {
		// Return empty list if budgets API not accessible
		return []core.Budget{}, nil
	}

	var budgetList []core.Budget
	for _, b := range result.Budgets {
		budget := core.Budget{
			Name:     aws.ToString(b.BudgetName),
			Currency: "USD",
		}

		// Parse budget limit
		if b.BudgetLimit != nil {
			limit, _ := strconv.ParseFloat(aws.ToString(b.BudgetLimit.Amount), 64)
			budget.Limit = limit
			budget.Currency = aws.ToString(b.BudgetLimit.Unit)
		}

		// Parse actual spend
		if b.CalculatedSpend != nil && b.CalculatedSpend.ActualSpend != nil {
			actual, _ := strconv.ParseFloat(aws.ToString(b.CalculatedSpend.ActualSpend.Amount), 64)
			budget.Actual = actual
		}

		// Parse forecasted spend
		if b.CalculatedSpend != nil && b.CalculatedSpend.ForecastedSpend != nil {
			forecast, _ := strconv.ParseFloat(aws.ToString(b.CalculatedSpend.ForecastedSpend.Amount), 64)
			budget.Forecast = &forecast
		}

		budgetList = append(budgetList, budget)
	}

	return budgetList, nil
}

// getBudgetAlerts returns budgets that have exceeded their limits.
func (p *Provider) getBudgetAlerts(ctx context.Context, accountID string) ([]core.Budget, error) {
	budgets, err := p.GetBudgets(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("failed to get budgets: %w", err)
	}

	var alerts []core.Budget
	for _, b := range budgets {
		if b.Actual > b.Limit {
			alerts = append(alerts, b)
		}
	}

	return alerts, nil
}
