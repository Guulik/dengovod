package forecast

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func TestCalendarCushionEffectivePlansAndRemainingDayCost(t *testing.T) {
	now := at("2026-07-09T21:01:00Z")
	today := date("2026-07-10")
	tomorrow := today.AddDays(1)
	// Move only today's bill onto tomorrow alongside the regular bill.
	series := event(domain.EventKindExpense, domain.NecessityRequired, 60_000, today.String())
	series.Recurrence.Type = domain.RecurrenceEveryNDays
	series.Recurrence.IntervalDays = new(1)
	series.Recurrence.Until = new(today.AddDays(2))
	category := uuid.New()
	series.CategoryID = &category
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 70_000, tomorrow.String())
	moved.Comment, moved.CategoryID = " Аренда ", &category
	cancelled := event(domain.EventKindExpense, domain.NecessityRequired, 90_000, today.String())
	paid := event(domain.EventKindExpense, domain.NecessityRequired, 60_000, tomorrow.String())
	bought := domain.PlannedOccurrence(paid, tomorrow)
	bought.Status, bought.EffectiveAt, bought.CountsTowardDayBudget = domain.OccurrenceConfirmed, &now, true
	extra := event(domain.EventKindExpense, domain.NecessityRequired, 1, tomorrow.String())
	snapshot := domain.FinancialSnapshot{
		Settings:   domain.UserSettings{BaseDayCost: domain.Rub(7)},
		Categories: []domain.Category{{ID: category, Name: "Жильё"}},
		DayCosts: []domain.DayCostVersion{
			{EffectiveFrom: today, Amount: domain.Rub(100_000)},
			{EffectiveFrom: tomorrow, Amount: domain.Rub(110_000)},
		},
		Overrides: []domain.DayCostOverride{
			{DateFrom: tomorrow, DateTo: tomorrow, DailyAmount: domain.Rub(120_000), Priority: 2},
			{DateFrom: tomorrow, DateTo: tomorrow, DailyAmount: domain.Rub(1), Priority: 1},
		},
		Events: []domain.FinancialEvent{series, moved, cancelled, paid, extra,
			event(domain.EventKindExpense, domain.NecessityOptional, 80_000, today.String()),
			event(domain.EventKindIncome, domain.NecessityRequired, 7_000_000, today.String())},
		OperationExceptions: []domain.OperationException{
			{Key: domain.OperationKey{EventID: series.ID, OriginalDate: today}, ReplacementID: &moved.ID},
			{Key: domain.OperationKey{EventID: series.ID, OriginalDate: today.AddDays(2)}},
		},
		Occurrences: []domain.EventOccurrence{bought, {EventID: cancelled.ID, Date: today, Status: domain.OccurrenceCancelled}},
	}
	q := CalendarCushionRequest{ReserveKopecks: 40_000, TargetDays: 1}
	result, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Base
	want := []CushionPayment{{"Жильё", 60_000}, {"Аренда", 70_000}, {"Обязательный расход", 1}}
	if got.FullDays != 1 || *got.ShortfallDate != tomorrow.String() || *got.DeficitKopecks != "250001" ||
		got.TargetKopecks != "40000" || got.TargetRemainingKopecks != "0" || got.DailyKopecks != "160000" ||
		got.RequiredKopecks != "130001" || !reflect.DeepEqual(got.Payments, want) || *got.RemainingKopecks != "800001" {
		t.Fatalf("wrong effective costs: %+v", got)
	}
	// A marked fact over budget cannot offset any subsequent day.
	snapshot.Occurrences[0].Amount = domain.Rub(150_000)
	result, err = CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil || result.Base.TargetKopecks != "0" || result.Base.DailyKopecks != "120000" {
		t.Fatalf("over-budget fact carried forward: %+v, %v", result, err)
	}
}

func TestCalendarCushionPurchaseAndReset(t *testing.T) {
	now := at("2026-07-10T11:00:00Z")
	snapshot := domain.FinancialSnapshot{Settings: domain.UserSettings{BaseDayCost: domain.Rub(100_000)}}
	q := CalendarCushionRequest{ReserveKopecks: 1_000_000, TargetDays: 1,
		Scenario: &CushionScenario{Purchase: &CushionPurchase{date("2026-07-11"), 300_000}}}
	result, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil {
		t.Fatal(err)
	}
	s := result.Scenario
	if result.Base.FullDays != 10 || *result.Base.ShortfallDate != "2026-07-20" || s.FullDays != 7 ||
		*s.ShortfallDate != "2026-07-17" || s.PurchaseKopecks != "300000" || s.TargetKopecks != "100000" ||
		*s.CurrentMilestone != 7 || *s.NextMilestone != 30 || *s.RemainingKopecks != "2300000" {
		t.Fatalf("purchase: %+v vs %+v", result.Base, s)
	}
	q.Scenario.ReserveKopecks = new(int64(0))
	q.TargetDays = 2
	changed, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil {
		t.Fatal(err)
	}
	s = changed.Scenario
	if s.FullDays != 0 || s.PurchaseKopecks != "0" || s.TargetKopecks != "500000" ||
		*s.DeficitKopecks != "100000" || *s.RemainingKopecks != "1000000" || s.CurrentMilestone != nil {
		t.Fatalf("purchase after shortage: %+v", s)
	}
	q.TargetDays, q.Scenario = 1, nil
	reset, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil || reset.Scenario != nil || !reflect.DeepEqual(result.Base, reset.Base) {
		t.Fatalf("reset changed base: %+v, %v", reset, err)
	}
}

func TestCalendarCushionWindowAndMilestones(t *testing.T) {
	now := at("2028-02-28T20:59:59Z")
	snapshot := domain.FinancialSnapshot{Settings: domain.UserSettings{BaseDayCost: domain.Rub(1)}}
	for _, tc := range []struct{ reserve, current, next int64 }{
		{0, 0, 7}, {6, 0, 7}, {7, 7, 30}, {29, 7, 30}, {30, 30, 90}, {89, 30, 90}, {90, 90, 180}, {179, 90, 180}, {180, 180, 0}, {365, 180, 0}, {366, 180, 0},
	} {
		q := CalendarCushionRequest{ReserveKopecks: tc.reserve, TargetDays: 366}
		result, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
		if err != nil || result.Today != "2028-02-28" || result.Through != "2029-02-27" {
			t.Fatalf("window: %+v, %v", result, err)
		}
		got := result.Base
		if got.FullDays != int(tc.reserve) || got.LowerBound != (tc.reserve == 366) || got.NoExpenses ||
			(got.CurrentMilestone == nil) != (tc.current == 0) || (tc.current > 0 && *got.CurrentMilestone != tc.current) ||
			(got.NextMilestone == nil) != (tc.next == 0) || (tc.next > 0 && *got.NextMilestone != tc.next) ||
			(got.RemainingKopecks == nil) != (tc.next == 0) || got.TargetKopecks != "366" ||
			(got.DeficitKopecks == nil) != got.LowerBound || (got.ShortfallDate == nil) != got.LowerBound {
			t.Fatalf("reserve %d: %+v", tc.reserve, got)
		}
	}
	snapshot.Settings.BaseDayCost = domain.Rub(0)
	snapshot.Events = []domain.FinancialEvent{event(domain.EventKindExpense, domain.NecessityRequired, 1, "2029-02-28")}
	q := CalendarCushionRequest{TargetDays: 366, Scenario: &CushionScenario{Purchase: &CushionPurchase{date("2029-02-27"), 1}}}
	result, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil || !result.Base.NoExpenses || !result.Base.LowerBound || result.Base.FullDays != 366 ||
		result.Scenario.NoExpenses || result.Scenario.FullDays != 365 || *result.Scenario.ShortfallDate != result.Through ||
		result.Scenario.TargetRemainingKopecks != "1" || *result.Scenario.DeficitKopecks != "1" {
		t.Fatalf("last day: %+v vs %+v, %v", result.Base, result.Scenario, err)
	}
}

func TestCalendarCushionBeyondInt64(t *testing.T) {
	now := at("2026-07-10T11:00:00Z")
	snapshot := domain.FinancialSnapshot{Settings: domain.UserSettings{BaseDayCost: domain.Rub(domain.MaxMoney)}}
	for range 1025 {
		snapshot.Events = append(snapshot.Events, event(domain.EventKindExpense, domain.NecessityRequired, domain.MaxMoney, "2026-07-10"))
	}
	q := CalendarCushionRequest{ReserveKopecks: domain.MaxMoney, TargetDays: 366, Scenario: &CushionScenario{
		Purchase: &CushionPurchase{date("2026-07-10"), domain.MaxMoney},
	}}
	result, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Base
	if got.FullDays != 0 || len(got.Payments) != 1025 || got.RequiredKopecks != "9232379236109515775" ||
		*got.DeficitKopecks != "9232379236109515775" || *got.RemainingKopecks != "9286422431637961721" ||
		got.TargetKopecks != "12529014163344718481" || got.TargetRemainingKopecks != "12520006964089977490" ||
		result.Scenario.TargetKopecks != "12538021362599459472" || *result.Scenario.DeficitKopecks != "9241386435364256766" {
		t.Fatal("lost precision in costs, deficit or targets")
	}
}

func TestCalendarCushionNoPartialResult(t *testing.T) {
	now := at("2026-07-10T11:00:00Z")
	q := CalendarCushionRequest{TargetDays: 1}
	snapshot := domain.FinancialSnapshot{Settings: domain.UserSettings{BaseDayCost: domain.Rub(1)}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := CalculateCalendarCushion(ctx, snapshot, now, q); !errors.Is(err, context.Canceled) || got.Today != "" {
		t.Fatalf("cancelled: %+v, %v", got, err)
	}
	if got, err := CalculateCalendarCushion(t.Context(), snapshot, at("9999-01-01T00:00:00Z"), q); !errors.Is(err, domain.ErrValidation) || got.Today != "" {
		t.Fatalf("unsupported year: %+v, %v", got, err)
	}
	snapshot.Overrides = []domain.DayCostOverride{{DateFrom: date("2027-07-10"), DateTo: date("2027-07-10"), DailyAmount: domain.Rub(domain.MaxMoney + 1)}}
	if got, err := CalculateCalendarCushion(t.Context(), snapshot, now, q); !errors.Is(err, domain.ErrConflict) || got.Today != "" {
		t.Fatalf("bad cost after initial shortfall: %+v, %v", got, err)
	}
	snapshot.Overrides = nil
	for range maxExpandedOccurrences/366 + 1 {
		e := event(domain.EventKindExpense, domain.NecessityRequired, 1, "2026-07-10")
		e.Recurrence.Type, e.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, new(1)
		snapshot.Events = append(snapshot.Events, e)
	}
	if got, err := CalculateCalendarCushion(t.Context(), snapshot, now, q); !errors.Is(err, domain.ErrValidation) || got.Today != "" {
		t.Fatalf("too many operations: %+v, %v", got, err)
	}
}

func TestCushionPaymentInvisibleName(t *testing.T) {
	id := uuid.New()
	o := domain.EventOccurrence{Comment: " \ufeff ", CategoryID: &id}
	if got := paymentName(o, map[uuid.UUID]string{id: "Rent"}); got != "Rent" {
		t.Fatal(got)
	}
	if got := paymentName(o, map[uuid.UUID]string{id: "\ufeff"}); got != "Обязательный расход" {
		t.Fatal(got)
	}
}
