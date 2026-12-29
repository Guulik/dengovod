package forecast

import (
	"errors"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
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
			_, err := ValidateDayTotalsChange(before, after)
			if !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("masked overflow: %v", err)
			}
			if _, err = ValidateDayTotalsChange(after, before); err != nil {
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
		changed, err := ValidateDayTotalsChange(old, next)
		if err != nil || changed != (cost > 100) {
			t.Fatalf("day cost %d: changed=%v, err=%v", cost, changed, err)
		}
	}
}

func TestValidateCurrentPlanTotalsChange(t *testing.T) {
	in := baseInput("2026-08-01T11:00:00Z", "2026-08-01T08:00:00Z", 0, 0, domain.HorizonCustomDate, "2026-08-01")
	// A legacy overflow in today's income column persists during each edit.
	in.Events = []domain.FinancialEvent{
		event(domain.EventKindIncome, domain.NecessityRequired, domain.MaxMoney, "2026-08-01"),
		event(domain.EventKindIncome, domain.NecessityRequired, 1, "2026-08-01"),
		event(domain.EventKindExpense, domain.NecessityRequired, domain.MaxMoney-1, "2026-08-01"),
		rangeExpense("2026-07-30", "2026-08-01", 2),
	}
	day := func(in Input) Output {
		t.Helper()
		out, err := OperationDays(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, kind := range []domain.EventNecessity{domain.NecessityRequired, domain.NecessityOptional} {
		in.Events[2].Necessity, in.Events[3].Necessity = kind, kind
		overflow := day(in)
		carried := overflow.OngoingRanges[0]
		cancelled := carried
		cancelled.Status = domain.OccurrenceCancelled
		closed := in
		closed.Occurrences = []domain.EventOccurrence{cancelled}
		before := day(closed)
		if err := ValidateCurrentPlanTotalsChange(before, overflow); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("%s overflow masked by old income overflow: %v", kind, err)
		}
		if err := ValidateCurrentPlanTotalsChange(overflow, before); err != nil {
			t.Fatalf("%s repair blocked: %v", kind, err)
		}
		// The same check applies to editing a single-date plan next to
		// an open range. Equality with MaxMoney is allowed.
		in.Events[2].Amount.Amount--
		limit := day(in)
		in.Events[2].Amount.Amount++
		if err := ValidateCurrentPlanTotalsChange(before, limit); err != nil {
			t.Fatalf("limit rejected: %v", err)
		}
		if err := ValidateCurrentPlanTotalsChange(limit, overflow); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("exact plan edit overflow missed: %v", err)
		}
		closed.Occurrences[0].Status, closed.Occurrences[0].EffectiveAt = domain.OccurrenceConfirmed, &in.AsOf
		if err := ValidateCurrentPlanTotalsChange(before, day(closed)); err != nil {
			t.Fatalf("fact treated as an open plan: %v", err)
		}
		goal := in
		goal.PlanGoalIDs = map[domain.OperationKey]uuid.UUID{carried.OperationKey(): uuid.New()}
		if err := ValidateCurrentPlanTotalsChange(before, day(goal)); err != nil {
			t.Fatalf("goal plan charged to free funds: %v", err)
		}
	}
}
