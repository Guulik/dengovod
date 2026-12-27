package forecast

import (
	"errors"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func TestDayTotalsSeparateOverflows(t *testing.T) {
	income := domain.EventOccurrence{Kind: domain.EventKindIncome, Status: domain.OccurrencePlanned, Amount: domain.Rub(domain.MaxMoney)}
	required := domain.EventOccurrence{Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, Status: domain.OccurrenceConfirmed, Amount: domain.Rub(domain.MaxMoney)}
	optional := required
	optional.Necessity = domain.NecessityOptional
	marked := required
	marked.CountsTowardDayBudget = true
	extraMarked := optional
	extraMarked.CountsTowardDayBudget = true
	for _, tc := range []struct {
		name             string
		old, full, extra domain.EventOccurrence
	}{
		{"income", required, income, income},
		{"required", income, required, required},
		{"optional", income, optional, optional},
		{"marked across kinds", income, marked, extraMarked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := domain.DayProjection{Events: []domain.EventOccurrence{tc.old, tc.old, tc.full}}
			extra := tc.extra
			extra.Amount = domain.Rub(1)
			after := domain.DayProjection{Events: append(before.Events, extra)}
			_, err := ValidateDayTotalsChange(before, after, &Input{}, &Input{})
			if !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("masked overflow: %v", err)
			}
			if _, err = ValidateDayTotalsChange(after, before, &Input{}, &Input{}); err != nil {
				t.Fatalf("repair blocked: %v", err)
			}
		})
	}
}

func TestDayTotalsReserveOnlyChangesWhenUnusedCostChanges(t *testing.T) {
	marked := domain.EventOccurrence{Kind: domain.EventKindExpense, Status: domain.OccurrenceConfirmed, CountsTowardDayBudget: true, Amount: domain.Rub(100)}
	for _, cost := range []int64{0, 50, 100, 101, 200} {
		old := domain.DayProjection{DayCost: domain.Rub(cost), Events: []domain.EventOccurrence{marked, marked}}
		next := domain.DayProjection{DayCost: old.DayCost, Events: []domain.EventOccurrence{marked}}
		changed, err := ValidateDayTotalsChange(old, next, &Input{}, &Input{})
		if err != nil || changed != (cost > 100) {
			t.Fatalf("day cost %d: changed=%v, err=%v", cost, changed, err)
		}
	}
}
