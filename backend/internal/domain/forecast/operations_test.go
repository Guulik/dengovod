package forecast

import (
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func TestOperationMoveOntoOccupiedDayAndDelete(t *testing.T) {
	input := baseInput("2026-07-11T12:00:00Z", "2026-07-09T08:00:00Z", 10000, 0, domain.HorizonCustomDate, "2026-07-13")
	input.RangeTo = date("2026-07-14")
	source := event(domain.EventKindExpense, domain.NecessityRequired, 600, "2026-07-10")
	step, end := 1, date("2026-07-13")
	source.Recurrence.Type = domain.RecurrenceEveryNDays
	source.Recurrence.IntervalDays, source.Recurrence.Until = &step, &end
	for _, day := range []string{"2026-07-10", "2026-07-11"} {
		o := domain.PlannedOccurrence(source, date(day))
		executed := o.Date.Time()
		o.Status, o.EffectiveAt = domain.OccurrenceConfirmed, &executed
		input.Occurrences = append(input.Occurrences, o)
	}
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 650, "2026-07-13")
	key := domain.OperationKey{EventID: source.ID, OriginalDate: date("2026-07-12")}
	input.Events = []domain.FinancialEvent{source, moved}
	input.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
	got, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	day := got.Days[2]
	if len(got.Days[1].Events) != 0 || len(day.Events) != 2 || len(got.Days[3].Events) != 0 ||
		day.RequiredTotal.Amount != 1250 || got.Summary.CurrentBalance.Amount != 8800 || got.Summary.MoneyForLife.Amount != 7550 {
		t.Fatalf("moved: days=%+v summary=%+v", got.Days, got.Summary)
	}
	amounts := map[domain.OperationKey]int64{}
	for _, o := range day.Events {
		amounts[o.OperationKey()] = o.Amount.Amount
		if o.PlanDate() != end {
			t.Fatalf("incorrect scheduled date: %+v", o)
		}
	}
	neighbor := domain.OperationKey{EventID: source.ID, OriginalDate: end}
	if amounts[key] != 650 || amounts[neighbor] != 600 {
		t.Fatalf("merged operations or leaked ID: %+v", amounts)
	}
	input.Events = input.Events[:1]
	input.OperationExceptions[0].ReplacementID = nil
	got, err = CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Days[1].Events) != 0 || len(got.Days[2].Events) != 1 || got.Days[2].Events[0].OperationKey() != neighbor ||
		got.Summary.CurrentBalance.Amount != 8800 || got.Summary.MoneyForLife.Amount != 8200 {
		t.Fatalf("deleted: days=%+v summary=%+v", got.Days, got.Summary)
	}
}

func TestNextIncomeSkipsExceptionsAndUsesReplacementStatus(t *testing.T) {
	input := baseInput("2026-07-30T12:00:00Z", "2026-07-30T08:00:00Z", 10000, 100, domain.HorizonNextIncome, "")
	input.RangeTo = date("2026-08-02")
	series := event(domain.EventKindIncome, domain.NecessityRequired, 500, "0001-01-01")
	step := 1
	series.Recurrence.Type, series.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &step
	other := event(domain.EventKindExpense, domain.NecessityRequired, 400, "9999-12-31")
	moved := event(domain.EventKindIncome, domain.NecessityRequired, 650, "2026-07-31")
	input.Events = []domain.FinancialEvent{series, other, moved}
	for _, day := range []string{"2026-07-30", "2026-07-31"} {
		input.OperationExceptions = append(input.OperationExceptions, domain.OperationException{
			Key: domain.OperationKey{EventID: series.ID, OriginalDate: date(day)},
		})
	}
	key := domain.OperationKey{EventID: other.ID, OriginalDate: other.Recurrence.StartDate}
	input.OperationExceptions = append(input.OperationExceptions, domain.OperationException{Key: key, ReplacementID: &moved.ID})
	got, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary.HorizonDate != date("2026-07-31") || got.Summary.MoneyForLife.Amount != 9900 ||
		len(got.Days[0].Events) != 0 || len(got.Days[1].Events) != 1 || got.Days[1].Events[0].OperationKey() != key {
		t.Fatalf("replacement not selected: %+v %+v", got.Days, got.Summary)
	}
	input.Occurrences = []domain.EventOccurrence{
		{EventID: key.EventID, Date: key.OriginalDate, Status: domain.OccurrenceCancelled},
		{EventID: series.ID, Date: date("2026-08-01"), Status: domain.OccurrenceCancelled},
	}
	got, err = CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary.HorizonDate != date("2026-08-02") || got.Summary.MoneyForLife.Amount != 9700 ||
		len(got.Days[1].Events) != 1 || got.Days[1].Events[0].Status != domain.OccurrenceCancelled ||
		got.Days[1].Events[0].Amount.Amount != 650 || got.Days[1].Events[0].PlanMissing || got.Days[1].IncomeTotal.Amount != 0 {
		t.Fatalf("cancelled replacement counted: %+v %+v", got.Days, got.Summary)
	}
}

func TestMovedFactUsesPostedDateAndSnapshot(t *testing.T) {
	source := event(domain.EventKindIncome, domain.NecessityRequired, 1000, "2026-07-31")
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 650, "2026-08-01")
	executed := at("2026-08-01T21:01:00Z")
	fact := domain.EventOccurrence{
		EventID: source.ID, Date: source.Recurrence.StartDate, Status: domain.OccurrenceConfirmed,
		EffectiveAt: &executed, Kind: domain.EventKindExpense, Amount: domain.Rub(600), Comment: "posted",
	}
	snapshot := domain.FinancialSnapshot{
		Revision: 45, Anchors: []domain.BalanceAnchor{{Amount: domain.Rub(10000), AnchoredAt: at("2026-07-30T08:00:00Z")}},
		Events: []domain.FinancialEvent{source, moved}, Occurrences: []domain.EventOccurrence{fact},
		OperationExceptions: []domain.OperationException{{Key: fact.OperationKey(), ReplacementID: &moved.ID}},
	}
	input := FromSnapshot(snapshot, at("2026-08-02T12:00:00Z"))
	input.RangeFrom, input.RangeTo = date("2026-07-31"), date("2026-08-02")
	got, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 45 || got.Summary.CurrentBalance.Amount != 9400 || len(got.Days[0].Events) != 0 ||
		len(got.Days[1].Events) != 0 || len(got.Days[2].Events) != 1 {
		t.Fatalf("fact duplicated: %+v %+v", got.Days, got.Summary)
	}
	o := got.Days[2].Events[0]
	if o.PlanMissing || o.OperationKey() != fact.OperationKey() || o.PlanDate() != moved.Recurrence.StartDate || o.Amount != fact.Amount || o.Comment != fact.Comment {
		t.Fatalf("fact changed: %+v", o)
	}
	if snapshot.Occurrences[0] != fact {
		t.Fatal("calculation modified snapshot")
	}
	input.Occurrences = nil
	restored, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	plans := restored.Days[1].Events
	if len(plans) != 1 || plans[0].PlanMissing || plans[0].Status != domain.OccurrencePlanned ||
		plans[0].OperationKey() != fact.OperationKey() || plans[0].Amount != moved.Amount ||
		len(restored.Days[0].Events) != 0 || len(restored.Days[2].Events) != 0 {
		t.Fatalf("wrong plan restored: %+v", restored.Days)
	}
}

func TestNextIncomeSkipsMovedConfirmationAtCalendarLimit(t *testing.T) {
	input := baseInput("9999-12-31T12:00:00Z", "9999-12-31T08:00:00Z", 10000, 100, domain.HorizonNextIncome, "")
	source := event(domain.EventKindIncome, domain.NecessityRequired, 500, "9999-12-30")
	moved := event(domain.EventKindIncome, domain.NecessityRequired, 650, "9999-12-31")
	input.Events = []domain.FinancialEvent{source, moved}
	key := domain.OperationKey{EventID: source.ID, OriginalDate: source.Recurrence.StartDate}
	input.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
	posted := at("9999-12-31T10:00:00Z")
	input.Occurrences = []domain.EventOccurrence{{
		EventID: source.ID, Date: key.OriginalDate, Amount: moved.Amount, Kind: moved.Kind,
		Status: domain.OccurrenceConfirmed, EffectiveAt: &posted,
	}}
	got, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	// At the last day the next-income and month-end dates coincide.
	// Only the month-end fallback reserves today's cost.
	if got.Summary.DaysUntilHorizon != 1 || got.Summary.MoneyForLife.Amount != 10550 ||
		len(got.Days[0].Events) != 1 || got.Days[0].Events[0].OperationKey() != key {
		t.Fatalf("counted posted income as upcoming: %+v %+v", got.Summary, got.Days)
	}
}

func TestCalendarPlanMissingUsesSourceRuleOutsideWindow(t *testing.T) {
	input := baseInput("2026-08-03T12:00:00Z", "2026-07-30T08:00:00Z", 10000, 0, domain.HorizonEndOfMonth, "")
	source := event(domain.EventKindExpense, domain.NecessityRequired, 600, "2026-07-31")
	executed := at("2026-08-03T09:00:00Z")
	fact := domain.PlannedOccurrence(source, source.Recurrence.StartDate)
	fact.Status, fact.EffectiveAt = domain.OccurrenceConfirmed, &executed
	input.Occurrences = []domain.EventOccurrence{fact}
	input.Events = []domain.FinancialEvent{source}
	check := func(wantMissing bool) {
		t.Helper()
		got, err := CalculateContext(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		items := got.Days[0].Events
		if len(items) != 1 || items[0].PlanMissing != wantMissing || items[0].Amount != fact.Amount ||
			got.Summary.CurrentBalance.Amount != 9400 {
			t.Fatalf("want plan missing=%t: %+v %+v", wantMissing, items, got.Summary)
		}
	}
	check(false)
	input.Events[0].Recurrence.StartDate = date("2026-08-01")
	check(true)
	input.Events = nil
	input.Occurrences[0].SeriesDeleted = true
	check(true)
	input.LegacyFacts, input.Occurrences = input.Occurrences, nil
	input.LegacyFacts[0].LegacyFact = true
	input.Events = []domain.FinancialEvent{source}
	check(true)
}

func TestDetachedCancellationCannotRestoreMissingDate(t *testing.T) {
	input := baseInput("2026-08-01T12:00:00Z", "2026-07-30T08:00:00Z", 10000, 0, domain.HorizonEndOfMonth, "")
	source := event(domain.EventKindExpense, domain.NecessityRequired, 600, "2026-08-02")
	input.Events = []domain.FinancialEvent{source}
	input.RangeTo = source.Recurrence.StartDate
	cancelled := domain.PlannedOccurrence(source, input.RangeFrom)
	cancelled.Status = domain.OccurrenceCancelled
	input.Occurrences = []domain.EventOccurrence{cancelled}
	got, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	old, active := got.Days[0].Events, got.Days[1].Events
	if len(old) != 1 || !old[0].PlanMissing || old[0].Status != domain.OccurrenceCancelled ||
		len(active) != 1 || active[0].PlanMissing || active[0].Status != domain.OccurrencePlanned ||
		got.Summary.RequiredRemaining.Amount != 600 || input.Occurrences[0].PlanMissing {
		t.Fatalf("detached cancellation affected rule: %+v %+v", got.Days, got.Summary)
	}
}
