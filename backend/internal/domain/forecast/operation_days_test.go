package forecast

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func TestOperationDaysFarWindow(t *testing.T) {
	input := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", 10000, 95, domain.HorizonNextIncome, "")
	input.Revision = 83
	source := event(domain.EventKindIncome, domain.NecessityRequired, 500, "0001-01-01")
	step := 1
	source.Recurrence.Type, source.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &step
	key := domain.OperationKey{EventID: source.ID, OriginalDate: input.RangeFrom}
	for _, far := range []domain.CalendarDate{input.RangeFrom.AddDays(MaxForecastDays + 1), date("9999-12-31")} {
		t.Run(far.String(), func(t *testing.T) {
			moved := event(domain.EventKindExpense, domain.NecessityRequired, 700, far.String())
			input.Events = []domain.FinancialEvent{source, moved}
			input.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
			input.RangeFrom, input.RangeTo = far, far
			input.Overrides = []domain.DayCostOverride{{DateFrom: far, DateTo: far, DailyAmount: domain.Rub(101)}}
			if _, err := CalculateContext(t.Context(), input); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("ordinary forecast must remain bounded: %v", err)
			}
			out, err := OperationDays(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if out.Revision != 83 || len(out.Days) != 1 || out.Days[0].Date != far || out.Days[0].DayCost != domain.Rub(101) {
				t.Fatalf("invalid window: %+v", out)
			}
			items := out.Days[0].Events
			if len(items) != 2 || items[0].EventID != source.ID || items[0].Date != far ||
				items[1].OperationKey() != key || items[1].PlanDate() != far || items[1].Amount != moved.Amount {
				t.Fatalf("lost neighboring or moved payment: %+v", items)
			}
		})
	}
}

func TestOperationDaysRecoverPlanFromOverflow(t *testing.T) {
	input := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", domain.MaxMoney-100, 0, domain.HorizonCustomDate, "2026-07-11")
	input.Revision = 42
	income := event(domain.EventKindIncome, domain.NecessityRequired, 200, "2026-07-11")
	input.Events = []domain.FinancialEvent{income}
	var overflow *domain.DomainError
	if _, err := CalculateContext(t.Context(), input); !errors.As(err, &overflow) || overflow.Code != "CALCULATION_OVERFLOW" {
		t.Fatalf("expected forecast overflow, got %v", err)
	}
	out, err := OperationDays(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if out.Revision != 42 || out.Summary != nil || out.Anchor != nil || len(out.Days) != 1 {
		t.Fatalf("operations-only envelope: %+v", out)
	}
	day := out.Days[0]
	if day.ExpectedBalance != nil || day.MoneyForLife != nil || day.IncomeTotal != (domain.Money{}) ||
		day.RequiredTotal != (domain.Money{}) || day.OptionalTotal != (domain.Money{}) ||
		len(day.Events) != 1 || day.Events[0].Amount != income.Amount {
		t.Fatalf("incomplete operation or fabricated totals: %+v", day)
	}
	input.OperationExceptions = []domain.OperationException{{Key: day.Events[0].OperationKey()}}
	input.Revision++
	restored, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != 43 || len(restored.Days[0].Events) != 0 || restored.Summary.MoneyForLife != domain.Rub(domain.MaxMoney-100) {
		t.Fatalf("ordinary calendar not restored: %+v", restored)
	}
}

func TestOperationDaysMatchesCalculatedWindow(t *testing.T) {
	input := baseInput("2026-08-01T12:00:00Z", "2026-07-30T08:00:00Z", 10000, 100, domain.HorizonEndOfMonth, "")
	input.RangeFrom, input.RangeTo = date("2026-07-31"), date("2026-08-02")
	source := event(domain.EventKindExpense, domain.NecessityRequired, 500, "2026-07-31")
	step := 1
	source.Recurrence.Type, source.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &step
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 600, "2026-08-02")
	input.Events = []domain.FinancialEvent{source, moved}
	fact := domain.PlannedOccurrence(source, input.RangeFrom)
	paid := at("2026-07-31T21:02:00Z")
	fact.Status, fact.EffectiveAt = domain.OccurrenceConfirmed, &paid
	cancelled := domain.PlannedOccurrence(source, date("2026-08-01"))
	cancelled.Status = domain.OccurrenceCancelled
	input.OperationExceptions = []domain.OperationException{{Key: cancelled.OperationKey(), ReplacementID: &moved.ID}}
	input.Occurrences = []domain.EventOccurrence{fact, cancelled}
	full, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	only, err := OperationDays(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(only.Days) != 3 || len(only.Days[0].Events) != 0 || len(only.Days[1].Events) != 1 || len(only.Days[2].Events) != 2 {
		t.Fatalf("unexpected projection: %+v", only.Days)
	}
	for i, day := range only.Days {
		want := full.Days[i]
		if day.Date != want.Date || day.DayCost != want.DayCost || !reflect.DeepEqual(day.Events, want.Events) {
			t.Fatalf("inconsistent day: %+v vs %+v", day, want)
		}
	}
}

func TestOperationDaysBoundsAndCancellation(t *testing.T) {
	input := Input{AsOf: at("2026-07-11T12:00:00Z"), RangeFrom: date("0001-01-01")}
	input.RangeTo = input.RangeFrom.AddDays(365)
	if got, err := OperationDays(t.Context(), input); err != nil || len(got.Days) != 366 {
		t.Fatalf("expected 366 days, got %d, %v", len(got.Days), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := OperationDays(ctx, input); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
	for _, days := range []int{366, -1} {
		input.RangeTo = input.RangeFrom.AddDays(days)
		if _, err := OperationDays(t.Context(), input); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid range %d: %v", days, err)
		}
	}
}
