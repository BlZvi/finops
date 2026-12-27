package commitments

import (
	"strings"
	"testing"
	"time"
)

func TestAzureCoverageUsesEligibleUsageOnce(t *testing.T) {
	const catalog = "\ufeff\"MeterId\",x_CommitmentDiscountSpendEligibility,x_CommitmentDiscountUsageEligibility\nm1,Eligible,Eligible\nm2,Not Eligible,Not Eligible\n"
	const csv = `SubscriptionId,Date,ChargeType,MeterId,PricingModel,MeterCategory,BillingCurrencyCode,paygCostInBillingCurrency
abc,2026-02-01,Usage,m1,Reservation,VM,EUR,12
abc,2/2/2026,Usage,M1,SavingsPlan,VM,EUR,8
abc,2026-02-01,Usage,m1,OnDemand,VM,EUR,5
abc,2026-02-01,Usage,m1,OnDemand,VM,USD,8
abc,2026-02-01,Usage,m1,Spot,VM,EUR,90
abc,2026-02-01,Usage,m2,OnDemand,VM,EUR,99
abc,2026-02-01,Purchase,m1,SavingsPlan,VM,EUR,99
abc,2026-02-01,UnusedReservation,m1,Reservation,VM,EUR,99
abc,2026-02-03,Usage,m1,SavingsPlan,VM,EUR,500
def,2026-02-01,Usage,m1,OnDemand,VM,EUR,99
`
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	get := func(input, sub string) ([]Line, error) {
		return AzureCoverage(strings.NewReader(input), strings.NewReader(catalog), sub, d, d.AddDate(0, 0, 2))
	}
	rows, err := get(csv, "ABC")
	if err != nil || len(rows) != 2 || rows[0].Currency != "EUR" || *rows[0].Coverage != 80 || *rows[0].Eligible != 25 || *rows[0].Covered != 20 || rows[1].Currency != "USD" || *rows[1].Coverage != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := get(csv, "absent"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	for _, bad := range []string{"NaN", "-5", "Inf", ""} {
		if _, err := get(strings.Replace(csv, "EUR,12", "EUR,"+bad, 1), "ABC"); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestCommitmentValidation(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	r := Demo(now)
	if err := r.Validate(now); err != nil || r.Lines[3].Coverage != nil || *r.Lines[2].Coverage != 0 {
		t.Fatal(r, err)
	}
	if err := r.Lines[0].Measure(0, 0); err != nil || r.Lines[0].Coverage != nil || r.Lines[0].Eligible == nil {
		t.Fatal(r, err)
	}
	r.Lines[0].Coverage = new(float64)
	if r.Validate(now) == nil {
		t.Fatal("accepted coverage with zero denominator")
	}
	r = Demo(now)
	r.Lines = append(r.Lines, r.Lines[1])
	if r.Validate(now) == nil {
		t.Fatal("accepted duplicate coverage")
	}
}
