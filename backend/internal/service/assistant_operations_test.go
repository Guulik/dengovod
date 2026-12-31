package service

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/google/uuid"
)

type operationSnapshotStore struct {
	repository.Store
	snapshot domain.FinancialSnapshot
}

func (s *operationSnapshotStore) FinancialSnapshot(context.Context, uuid.UUID) (domain.FinancialSnapshot, error) {
	return s.snapshot, nil
}

func TestAssistantOperationAcrossMonthBoundary(t *testing.T) {
	owner, salaryID := uuid.New(), uuid.New()
	code := domain.CategorySystemSalary
	original := domain.CalendarDate{Year: 2026, Month: 7, Day: 31}
	scheduled := original.AddDays(2)
	source := domain.FinancialEvent{ID: uuid.New(), Kind: domain.EventKindIncome, Amount: domain.Rub(1000),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: original}}
	moved := domain.FinancialEvent{ID: uuid.New(), Kind: domain.EventKindIncome, Amount: domain.Rub(1500), CategoryID: &salaryID,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: scheduled}}
	key := domain.OperationKey{EventID: source.ID, OriginalDate: original}
	store := &operationSnapshotStore{snapshot: domain.FinancialSnapshot{
		Categories: []domain.Category{{ID: salaryID, SystemCode: &code}}, Settings: domain.UserSettings{HorizonPolicy: domain.HorizonNextIncome},
		Events: []domain.FinancialEvent{source, moved}, OperationExceptions: []domain.OperationException{{Key: key, ReplacementID: &moved.ID}},
	}}
	app := New(store)
	today := original.AddDays(1)
	app.Now = func() time.Time { return today.Time().Add(time.Hour) }
	read := func(day domain.CalendarDate) AssistantSnapshot {
		t.Helper()
		body, err := app.AssistantSnapshotJSON(t.Context(), owner, day, day)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, []byte(moved.ID.String())) {
			t.Fatal("internal ID in v1 response")
		}
		if bytes.Contains(body, []byte(`"plan_available"`)) || bytes.Contains(body, []byte(`"plan_missing"`)) {
			t.Fatal("calendar-only field in v1 response")
		}
		var got AssistantSnapshot
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if got.Version != 1 || !got.Capabilities.RecurringPlans || got.Capabilities.Writes {
			t.Fatalf("v1 capabilities changed: %+v", got.Capabilities)
		}
		return got
	}
	id := source.ID.String() + ":2026-07-31"
	if got := read(original); len(got.Plans) != 0 || len(got.Operations) != 0 || got.NextSalary != nil {
		t.Fatalf("original day leaked: %+v", got)
	}
	got := read(scheduled)
	if len(got.Plans) != 1 || got.Plans[0].OccurrenceID != id || got.Plans[0].ScheduledDate != "2026-08-02" ||
		got.Plans[0].Overdue || got.NextSalary == nil || got.NextSalary.OccurrenceID != id || got.NextSalary.Amount.Amount != 1500 {
		t.Fatalf("scheduled replacement: %+v", got)
	}
	store.snapshot.Occurrences = []domain.EventOccurrence{{EventID: source.ID, Date: original, Status: domain.OccurrenceCancelled}}
	if cancelled := read(original); len(cancelled.Plans) != 0 {
		t.Fatalf("cancelled plan returned on original date: %+v", cancelled.Plans)
	}
	if cancelled := read(scheduled); len(cancelled.Plans) != 1 || cancelled.Plans[0].Status != domain.OccurrenceCancelled || cancelled.NextSalary != nil {
		t.Fatalf("cancelled plan lost: %+v", cancelled)
	}
	today = scheduled.AddDays(1)
	executed := today.Time()
	store.snapshot.Occurrences = []domain.EventOccurrence{{EventID: source.ID, Date: original, Status: domain.OccurrenceConfirmed,
		EffectiveAt: &executed, Amount: domain.Rub(1500), Kind: domain.EventKindIncome}}
	got = read(today)
	if len(got.Operations) != 1 || got.Operations[0].OccurrenceID != id || got.Operations[0].ScheduledDate != "2026-08-02" ||
		got.Operations[0].EventID != source.ID || len(got.Plans) != 0 {
		t.Fatalf("posted replacement: %+v", got)
	}
	if plans := read(scheduled); len(plans.Plans) != 0 || len(plans.Operations) != 0 {
		t.Fatalf("duplicate after confirmation: %+v", plans)
	}
	store.snapshot.Events = nil
	store.snapshot.OperationExceptions = nil
	store.snapshot.Occurrences[0].SeriesDeleted = true
	if detached := read(today); len(detached.Operations) != 1 || !detached.Operations[0].SeriesDeleted {
		t.Fatalf("detached fact lost: %+v", detached)
	}
	store.snapshot.HasSavingsGoals = true
	if body, err := app.AssistantSnapshotJSON(t.Context(), owner, today, today); err == nil || body != nil {
		t.Fatal("savings profile visible via v1")
	}
}
