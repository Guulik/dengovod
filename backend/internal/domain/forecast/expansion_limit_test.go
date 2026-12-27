package forecast

import (
	"context"
	"errors"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

// Fill complete rules and cap the final one to put the window at an exact
// boundary without allocating a calendar of 200,000 entries in every test.
func denseWindow(count int) Input {
	from := date("2026-07-11")
	input := Input{RangeFrom: from, RangeTo: from.AddDays(MaxForecastDays)}
	step := 1
	for count > 0 {
		e := event(domain.EventKindExpense, domain.NecessityRequired, 1, "0001-01-01")
		e.Recurrence.Type, e.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &step
		if count <= MaxForecastDays {
			until := from.AddDays(count - 1)
			e.Recurrence.Until = &until
		}
		input.Events = append(input.Events, e)
		count -= MaxForecastDays + 1
	}
	return input
}

func TestExpansionLimitSubtractsExceptionsBeforeRejecting(t *testing.T) {
	input := denseWindow(maxExpandedOccurrences + 1)
	key := domain.OperationKey{EventID: input.Events[0].ID, OriginalDate: input.RangeFrom}
	input.OperationExceptions = []domain.OperationException{{Key: key}}
	if err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo); err != nil {
		t.Fatalf("exactly at limit after deletion: %v", err)
	}
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 2, "9999-12-31")
	input.OperationExceptions[0].ReplacementID = &moved.ID
	input.Events = append(input.Events, moved)
	if err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo); err != nil {
		t.Fatalf("replacement outside the window: %v", err)
	}
	input.OperationExceptions = nil
	input.Occurrences = []domain.EventOccurrence{{EventID: key.EventID, Date: key.OriginalDate, Status: domain.OccurrenceCancelled}}
	err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo)
	var validation *domain.DomainError
	if !errors.As(err, &validation) || validation.Code != "VALIDATION_ERROR" || validation.Field != "range" {
		t.Fatalf("cancellation remains a visible entry over the limit: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := checkExpansionLimit(ctx, input, input.RangeFrom, input.RangeTo); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
}

func TestExpansionLimitCountsFirstAndUntilInclusively(t *testing.T) {
	input := denseWindow(maxExpandedOccurrences - 3)
	e := event(domain.EventKindIncome, domain.NecessityRequired, 1, "2026-07-10")
	step := 2
	until := input.RangeFrom.AddDays(6)
	e.Recurrence.Type, e.Recurrence.IntervalDays, e.Recurrence.Until = domain.RecurrenceEveryNDays, &step, &until
	input.Events = append(input.Events, e)
	// The rule starts one day before the window. Days +1, +3 and +5 fit.
	if err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo); err != nil {
		t.Fatalf("three dates fit: %v", err)
	}
	until = input.RangeFrom.AddDays(7)
	if err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("fourth date on inclusive end must exceed limit: %v", err)
	}
	until = input.RangeFrom
	if err := checkExpansionLimit(t.Context(), input, input.RangeFrom, input.RangeTo); err != nil {
		t.Fatalf("rule ending before first occurrence: %v", err)
	}
}
