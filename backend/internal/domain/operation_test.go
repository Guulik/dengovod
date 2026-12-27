package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestOperationKeyRoundTrip(t *testing.T) {
	id := uuid.New()
	d := mustDate(t, "2028-02-29")
	o := EventOccurrence{EventID: id, Date: d, ScheduledDate: d.AddDays(3)}
	for text, want := range map[string]OperationKey{
		id.String() + ":2028-02-29": {EventID: id, OriginalDate: d},
		"legacy:" + id.String():     {EventID: id, Legacy: true},
	} {
		got, err := ParseOperationKey(text)
		o.LegacyFact = want.Legacy
		if err != nil || got != want || got.String() != text || o.OperationKey() != want {
			t.Fatalf("key %q: parsed %+v, derived %+v, err %v", text, got, o.OperationKey(), err)
		}
	}
	for _, malformed := range []string{
		"", "legacy", "legacy:" + uuid.Nil.String(), "legacy:" + id.String() + ":" + d.String(),
		uuid.Nil.String() + ":" + d.String(), id.String(), id.String() + ":2026-02-29",
		id.String() + ":0000-01-01", id.String() + ":2026-01-17T00:00:00Z",
		strings.ReplaceAll(id.String(), "-", "") + ":" + d.String(), "legacy:{" + id.String() + "}",
	} {
		if _, err := ParseOperationKey(malformed); !errors.Is(err, ErrValidation) {
			t.Errorf("invalid key %q returned %v", malformed, err)
		}
	}
}

func TestOperationPlanIgnoresStatusAndProtectsReplacementID(t *testing.T) {
	d := mustDate(t, "2026-07-12")
	step := 1
	source := FinancialEvent{ID: uuid.New(), Amount: Rub(600), Recurrence: RecurrenceRule{Type: RecurrenceEveryNDays, IntervalDays: &step, StartDate: d}}
	replacement := FinancialEvent{ID: uuid.New(), Amount: Rub(650), Recurrence: RecurrenceRule{Type: RecurrenceNone, StartDate: d.AddDays(1)}}
	original := OperationKey{EventID: source.ID, OriginalDate: d}
	deleted := OperationKey{EventID: source.ID, OriginalDate: d.AddDays(2)}
	s := FinancialSnapshot{
		Events:              []FinancialEvent{replacement, source},
		OperationExceptions: []OperationException{{Key: original, ReplacementID: &replacement.ID}, {Key: deleted}},
		Occurrences: []EventOccurrence{
			{EventID: source.ID, Date: d, Status: OccurrenceConfirmed, Amount: Rub(800)},
			{EventID: source.ID, Date: d.AddDays(1), Status: OccurrenceCancelled},
			{EventID: source.ID, Date: d.AddDays(-1), Status: OccurrenceConfirmed},
		},
	}
	plan, ok := s.OperationPlan(original)
	if !ok || plan.OperationKey() != original || plan.Status != OccurrencePlanned || plan.PlanDate() != d.AddDays(1) || plan.Amount != Rub(650) {
		t.Fatalf("replacement plan: %+v (%v)", plan, ok)
	}
	neighbor := OperationKey{EventID: source.ID, OriginalDate: d.AddDays(1)}
	plan, ok = s.OperationPlan(neighbor)
	if !ok || plan.Status != OccurrencePlanned || plan.PlanDate() != neighbor.OriginalDate || plan.Amount != Rub(600) {
		t.Fatalf("neighboring plan: %+v (%v)", plan, ok)
	}
	for _, key := range []OperationKey{
		deleted, {EventID: source.ID, OriginalDate: d.AddDays(-1)},
		{EventID: replacement.ID, OriginalDate: d.AddDays(1)}, {EventID: source.ID, Legacy: true},
		{EventID: uuid.New(), OriginalDate: d},
	} {
		if plan, ok := s.OperationPlan(key); ok {
			t.Fatalf("unexpected plan for %s: %+v", key, plan)
		}
	}
	s.Events = []FinancialEvent{source}
	if _, ok := s.OperationPlan(original); ok {
		t.Fatal("missing replacement revived original")
	}
}
