package forecast

import (
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func TestGoalPlansAreVisibleOutsideFreeForecast(t *testing.T) {
	in := baseInput("2026-07-10T09:00:00Z", "2026-07-10T08:00:00Z", 50000, 15000, domain.HorizonCustomDate, "2026-07-10")
	in.Events = []domain.FinancialEvent{
		event(domain.EventKindExpense, domain.NecessityRequired, 10000, "2026-07-10"),
		event(domain.EventKindExpense, domain.NecessityRequired, 30000, "2026-07-10"),
		event(domain.EventKindExpense, domain.NecessityOptional, 7000, "2026-07-10"),
	}
	goal := uuid.New()
	in.PlanGoalIDs = map[domain.OperationKey]uuid.UUID{}
	for _, e := range in.Events[1:] {
		in.PlanGoalIDs[domain.OperationKey{EventID: e.ID, OriginalDate: in.RangeFrom}] = goal
	}
	out, err := CalculateContext(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	d := out.Days[0]
	if d.RequiredTotal.Amount != 40000 || d.OptionalTotal.Amount != 7000 || len(d.Events) != 3 ||
		d.ExpectedBalance.Amount != 25000 || out.Summary.RequiredRemaining.Amount != 10000 ||
		out.Summary.OptionalRemaining.Amount != 0 || out.Summary.MoneyForLife.Amount != 25000 {
		t.Fatalf("wrong day or free forecast: %+v %+v", d, out.Summary)
	}
}

func TestSavingsHorizonUsesActualUnpaidIncomeDate(t *testing.T) {
	in := baseInput("2026-07-10T09:00:00Z", "2026-07-10T08:00:00Z", 0, 0, domain.HorizonNextIncome, "")
	var expected = "2026-07-31"
	check := func() {
		t.Helper()
		got, err := SavingsHorizon(t.Context(), in)
		if err != nil || got != date(expected) {
			t.Fatalf("horizon = %v, %v, want %s", got, err, expected)
		}
	}
	check()
	original := event(domain.EventKindIncome, domain.NecessityRequired, 100, "2026-07-10")
	in.Events = append(in.Events, original)
	expected = "2026-07-09"
	check()
	moved := event(domain.EventKindIncome, domain.NecessityRequired, 100, "2026-07-17")
	second := event(domain.EventKindIncome, domain.NecessityRequired, 100, "2026-07-20")
	in.Events = append(in.Events, moved, second)
	key := domain.OperationKey{EventID: original.ID, OriginalDate: in.RangeFrom}
	in.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
	expected = "2026-07-16"
	check()
	in.Occurrences = []domain.EventOccurrence{{EventID: key.EventID, Date: key.OriginalDate, Status: domain.OccurrenceCancelled}}
	expected = "2026-07-19"
	check()
	in.Occurrences = append(in.Occurrences, domain.EventOccurrence{EventID: second.ID, Date: second.Recurrence.StartDate, Status: domain.OccurrenceConfirmed, EffectiveAt: &in.AsOf})
	expected = "2026-07-31"
	check()
	in.Settings.HorizonPolicy = domain.HorizonCustomDate
	custom := date("2026-07-17")
	in.Settings.HorizonCustomDate = &custom
	expected = custom.String()
	check()
}
