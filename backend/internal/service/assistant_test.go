package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func assistantDate(t *testing.T, text string) domain.CalendarDate {
	t.Helper()
	d, err := domain.ParseDate(text)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAssistantSnapshotReadModel(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "assistant.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := New(store)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	owner, _, err := app.Login(ctx, "snapshot-owner")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := app.Login(ctx, "snapshot-other")
	if err != nil {
		t.Fatal(err)
	}
	categories, err := app.ListCategories(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	var salaryID *uuid.UUID
	for _, c := range categories {
		if c.SystemCode != nil && *c.SystemCode == domain.CategorySystemSalary {
			id := c.ID
			salaryID = &id
		}
	}
	if salaryID == nil {
		t.Fatal("missing salary category")
	}
	create := func(user uuid.UUID, date string, kind domain.EventKind, category *uuid.UUID, amount int64, comment string) domain.FinancialEvent {
		t.Helper()
		event, err := app.CreateEvent(ctx, domain.FinancialEvent{UserID: user, Kind: kind, Amount: domain.Rub(amount), CategoryID: category, Comment: comment, Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: assistantDate(t, date)}})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	create(other.ID, "2026-12-19", domain.EventKindIncome, nil, 900000, "foreign")
	create(owner.ID, "2026-12-17", domain.EventKindExpense, nil, 100, "overdue")
	create(owner.ID, "2026-12-19", domain.EventKindIncome, nil, 999, "Зарплата")
	salary := create(owner.ID, "2026-12-20", domain.EventKindIncome, salaryID, 50000, "payday")
	cancelled := create(owner.ID, "2026-12-19", domain.EventKindIncome, salaryID, 1000, "cancelled")
	if _, err = app.ChangeOccurrence(ctx, owner.ID, cancelled.ID, cancelled.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceCancelled}); err != nil {
		t.Fatal(err)
	}
	moved := create(owner.ID, "2026-12-15", domain.EventKindExpense, nil, 500, "moved")
	effective := time.Date(2026, 12, 16, 22, 0, 0, 0, time.UTC)
	if _, err = app.ChangeOccurrence(ctx, owner.ID, moved.ID, moved.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, EffectiveAt: &effective}); err != nil {
		t.Fatal(err)
	}
	if err = app.DeleteEvent(ctx, owner.ID, moved.ID); err != nil {
		t.Fatal(err)
	}
	from, to := assistantDate(t, "2026-12-17"), assistantDate(t, "2026-12-21")
	unknown, err := app.AssistantSnapshot(ctx, owner.ID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Balance.Status != "ANCHOR_REQUIRED" || unknown.Balance.Actual != nil || unknown.Balance.Estimated != nil || unknown.Forecast != nil || unknown.Cashflow[0].ExpectedBalance != nil {
		t.Fatalf("invented balance: %+v", unknown)
	}
	if len(unknown.Operations) != 1 || unknown.Operations[0].OccurrenceID != moved.ID.String()+":2026-12-15" || !unknown.Operations[0].SeriesDeleted || unknown.Operations[0].EffectiveAt == nil || !unknown.Operations[0].EffectiveAt.Equal(effective) {
		t.Fatalf("moved/deleted fact lost: %+v", unknown.Operations)
	}
	if len(unknown.Plans) != 4 || !unknown.Plans[0].Overdue || unknown.NextSalary == nil || unknown.NextSalary.OccurrenceID != salary.ID.String()+":2026-12-20" || unknown.NextSalary.Amount.Amount != 50000 {
		t.Fatalf("incorrect plans or salary: %+v", unknown)
	}
	settings, err := app.GetSettings(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	settings.BaseDayCost = domain.Rub(1000)
	if _, err = app.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if _, err = app.SetAnchor(ctx, owner.ID, 200000, now); err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	calls := 0
	app.Now = func() time.Time { calls++; return now }
	value, err := app.AssistantSnapshot(ctx, owner.ID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !value.AsOf.Equal(now) || value.Balance.Actual.Amount != 200000 || value.Balance.Estimated.Amount != 199000 {
		t.Fatalf("incorrect time or balances: %+v, clock calls=%d", value.Balance, calls)
	}
	uiBalance, err := app.GetBalance(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	uiForecast, err := app.Forecast(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if value.Balance.Estimated.Amount != uiBalance.ComputedBalance.Amount || value.Forecast.CurrentBalance.Amount != uiForecast.CurrentBalance.Amount || value.Forecast.MoneyForLife.Amount != uiForecast.MoneyForLife.Amount {
		t.Fatal("assistant diverges from UI calculation")
	}
	encoded, err := json.Marshal(unknown)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if string(wire["forecast"]) != "null" || string(wire["accounts"]) != "[]" || string(wire["version"]) != "1" {
		t.Fatalf("unexpected wire format: %s", encoded)
	}
	if _, err = app.AssistantSnapshot(ctx, owner.ID, to, from); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid range: %v", err)
	}
	if _, err = app.AssistantSnapshot(ctx, owner.ID, from, from.AddDays(366)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("oversize range: %v", err)
	}
}
