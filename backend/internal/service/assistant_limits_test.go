package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func assistantLimitApp(t *testing.T) (*App, uuid.UUID, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "assistant.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	app := New(store)
	app.Now = func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) }
	owner, _, err := app.Login(t.Context(), "assistant-limits")
	if err != nil {
		t.Fatal(err)
	}
	return app, owner.ID, path
}

func TestAssistantSnapshotJSONExactLimit(t *testing.T) {
	app, owner, _ := assistantLimitApp(t)
	ctx := t.Context()
	date := domain.DateFromTime(app.Now())
	event, err := app.CreateEvent(ctx, domain.FinancialEvent{
		UserID: owner, Kind: domain.EventKindExpense, Amount: domain.Rub(1),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: date},
	})
	if err != nil {
		t.Fatal(err)
	}
	model, err := app.AssistantSnapshot(ctx, owner, date, date)
	if err != nil {
		t.Fatal(err)
	}
	base, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	// A non-ASCII rune straddles the first sizing chunk. HTML escaping adds
	// five bytes per '<' and must count toward the exact wire limit.
	prefix := strings.Repeat("a", (32<<10)-1) + "Я"
	space := MaxAssistantSnapshotBytes - len(base) - len(prefix)
	event.Comment = prefix + strings.Repeat("<", space/6) + strings.Repeat("b", space%6)
	if _, err := app.UpdateEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	model.Plans[0].Comment = event.Comment
	want, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	body, err := app.AssistantSnapshotJSON(ctx, owner, date, date)
	if err != nil || len(body) != MaxAssistantSnapshotBytes || !bytes.Equal(body, want) {
		t.Fatalf("exact limit: bytes=%d err=%v", len(body), err)
	}

	event.Comment += "!"
	if _, err := app.UpdateEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	body, err = app.AssistantSnapshotJSON(ctx, owner, date, date)
	if !errors.Is(err, domain.ErrValidation) || body != nil {
		t.Fatalf("one extra byte: bytes=%d err=%v", len(body), err)
	}
}

func TestAssistantRecurringCommentBudget(t *testing.T) {
	app, owner, _ := assistantLimitApp(t)
	ctx := t.Context()
	date := domain.DateFromTime(app.Now())
	every := 1
	event, err := app.CreateEvent(ctx, domain.FinancialEvent{
		UserID: owner, Kind: domain.EventKindExpense, Amount: domain.Rub(1),
		Comment:    strings.Repeat("x", 512<<10),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceEveryNDays, StartDate: date, IntervalDays: &every},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Encoding 366 complete entries would duplicate 183 MiB of text.
	if body, err := app.AssistantSnapshotJSON(ctx, owner, date, date.AddDays(365)); !errors.Is(err, domain.ErrValidation) || body != nil {
		t.Fatalf("unexpected response: bytes=%d err=%v", len(body), err)
	}
	if model, err := app.AssistantSnapshot(ctx, owner, date, date.AddDays(7)); !errors.Is(err, domain.ErrValidation) || model.Version != 0 {
		t.Fatalf("typed snapshot was not rejected: version=%d err=%v", model.Version, err)
	}
	model, err := app.AssistantSnapshot(ctx, owner, date, date)
	if err != nil || len(model.Plans) != 1 || model.Plans[0].Comment != event.Comment {
		t.Fatalf("short range lost the full comment: err=%v", err)
	}
}

func TestAssistantOperationSizing(t *testing.T) {
	category := strings.Repeat("&", 512) + "\n<name>"
	op := AssistantOperation{
		CategoryName: &category,
		Comment:      strings.Repeat("я", (16<<10)-1) + "🙂\u2028\u2029\xff\x00\\\"",
	}
	wire, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	budget := assistantJSONBudget(len(wire))
	if err := budget.reserveOperation(t.Context(), op); err != nil || budget != 0 {
		t.Fatalf("escaping: remaining=%d err=%v", budget, err)
	}
	budget = assistantJSONBudget(len(wire) - 1)
	if err := budget.reserveOperation(t.Context(), op); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("missing size error: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	budget = MaxAssistantSnapshotBytes
	if err := budget.reserveOperation(ctx, op); !errors.Is(err, context.Canceled) || budget != MaxAssistantSnapshotBytes {
		t.Fatalf("cancelled sizing: remaining=%d err=%v", budget, err)
	}
}

func TestAssistantSameTimeLegacyAndDeletedOccurrence(t *testing.T) {
	app, owner, path := assistantLimitApp(t)
	ctx := t.Context()
	date := domain.DateFromTime(app.Now())
	event, err := app.CreateEvent(ctx, domain.FinancialEvent{
		UserID: owner, Kind: domain.EventKindIncome, Amount: domain.Rub(1),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: date},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.ChangeOccurrence(ctx, owner, event.ID, date, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed}); err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteEvent(ctx, owner, event.ID); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "INSERT INTO legacy_facts(id,user_id,effective_at,sequence,kind,amount,comment) VALUES(?,?,?,2,'INCOME',1,'')", event.ID, owner, app.Now())
	if err != nil {
		t.Fatal(err)
	}
	model, err := app.AssistantSnapshot(ctx, owner, date, date)
	if err != nil {
		t.Fatal(err)
	}
	ops := model.Operations
	if len(ops) != 2 || !ops[0].SeriesDeleted || !ops[1].SeriesDeleted ||
		ops[0].OccurrenceID != event.ID.String()+":"+date.String() || ops[1].OccurrenceID != "legacy:"+event.ID.String() {
		t.Fatal("legacy fact and deleted-series occurrence need distinct stable identifiers")
	}
}

func TestAssistantNextSalaryAtMoscowMidnight(t *testing.T) {
	app, owner, _ := assistantLimitApp(t)
	ctx := t.Context()
	categories, err := app.ListCategories(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var salary uuid.UUID
	for _, category := range categories {
		if category.SystemCode != nil && *category.SystemCode == domain.CategorySystemSalary {
			salary = category.ID
		}
	}
	payday := assistantDate(t, "2026-12-19")
	_, err = app.CreateEvent(ctx, domain.FinancialEvent{
		UserID: owner, Kind: domain.EventKindIncome, Amount: domain.Rub(1), CategoryID: &salary,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: payday},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, delta := range []time.Duration{-time.Nanosecond, 0, 23 * time.Hour} {
		app.Now = func() time.Time { return payday.Time().Add(delta).UTC() }
		model, err := app.AssistantSnapshot(ctx, owner, payday, payday)
		if err != nil || len(model.Plans) != 1 || model.Plans[0].Overdue || model.Plans[0].Status != domain.OccurrencePlanned {
			t.Fatalf("plan changed at offset %v: %v", delta, err)
		}
		if (model.NextSalary != nil) != (delta < 0) {
			t.Fatalf("wrong next_salary at Moscow midnight offset %v", delta)
		}
	}
}
