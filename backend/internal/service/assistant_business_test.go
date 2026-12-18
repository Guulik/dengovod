package service_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

type snapshotQA struct {
	t     *testing.T
	app   *service.App
	store *sqlite.Store
	path  string
	owner uuid.UUID
	now   time.Time
}

func snapshotOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func snapshotDate(t *testing.T, day string) domain.CalendarDate {
	t.Helper()
	d, err := domain.ParseDate(day)
	snapshotOK(t, err)
	return d
}
func snapshotTime(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	snapshotOK(t, err)
	return at
}
func newSnapshotQA(t *testing.T) *snapshotQA {
	p := filepath.Join(t.TempDir(), "snapshot.db")
	store, err := sqlite.Open(p)
	snapshotOK(t, err)
	t.Cleanup(func() { _ = store.Close() })
	q := &snapshotQA{t: t, app: service.New(store), store: store, path: p, now: snapshotTime(t, "2026-12-18T12:00:00Z")}
	q.app.Now = func() time.Time { return q.now }
	u, _, err := q.app.Login(context.Background(), "snapshot QA")
	snapshotOK(t, err)
	q.owner = u.ID
	return q
}
func (q *snapshotQA) event(day string, kind domain.EventKind, amount int64, category *uuid.UUID, comment string) domain.FinancialEvent {
	q.t.Helper()
	e, err := q.app.CreateEvent(context.Background(), domain.FinancialEvent{UserID: q.owner, Kind: kind, Amount: domain.Rub(amount), CategoryID: category, Comment: comment, Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: snapshotDate(q.t, day)}})
	snapshotOK(q.t, err)
	return e
}
func (q *snapshotQA) change(e domain.FinancialEvent, status domain.OccurrenceStatus, at *time.Time, budget *bool) {
	q.t.Helper()
	_, err := q.app.ChangeOccurrence(context.Background(), q.owner, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: status, EffectiveAt: at, CountsTowardDayBudget: budget})
	snapshotOK(q.t, err)
}
func (q *snapshotQA) read(from, to string) service.AssistantSnapshot {
	q.t.Helper()
	s, err := q.app.AssistantSnapshot(context.Background(), q.owner, snapshotDate(q.t, from), snapshotDate(q.t, to))
	snapshotOK(q.t, err)
	return s
}
func (q *snapshotQA) anchor(amount int64, at time.Time) {
	q.t.Helper()
	_, err := q.app.SetAnchor(context.Background(), q.owner, amount, at)
	snapshotOK(q.t, err)
}
func (q *snapshotQA) balance(s service.AssistantSnapshot, actual, estimated int64) {
	q.t.Helper()
	if s.Balance.Status != "AVAILABLE" || s.Balance.Actual == nil || s.Balance.Estimated == nil || s.Balance.Actual.Amount != actual || s.Balance.Estimated.Amount != estimated || s.Balance.Actual.Currency != "RUB" || s.Balance.Estimated.Currency != "RUB" {
		q.t.Fatalf("balance %+v want %d/%d", s.Balance, actual, estimated)
	}
}

func TestBusinessAssistantCompletedBudgetAndReconciliation(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := context.Background()
	q.now = snapshotTime(t, "2026-12-17T08:00:00Z")
	settings, err := q.app.GetSettings(ctx, q.owner)
	snapshotOK(t, err)
	settings.BaseDayCost = domain.Rub(1400)
	_, err = q.app.UpdateSettings(ctx, settings)
	snapshotOK(t, err)
	q.anchor(20000, q.now)
	q.now = snapshotTime(t, "2026-12-17T12:00:00Z")
	e := q.event("2026-12-17", domain.EventKindExpense, 200, nil, "marked")
	marked := true
	at := q.now
	q.change(e, domain.OccurrenceConfirmed, &at, &marked)
	q.balance(q.read("2026-12-17", "2026-12-18"), 19800, 19800)
	q.now = snapshotTime(t, "2026-12-17T21:00:00Z")
	s := q.read("2026-12-17", "2026-12-18")
	q.balance(s, 19800, 18600)
	if len(s.Operations) != 1 || !s.Operations[0].CountsTowardDayBudget || s.Cashflow[0].DayCost.Amount != 1400 {
		t.Fatalf("budget/operations: %+v", s)
	}
	ui, err := q.app.GetBalance(ctx, q.owner)
	snapshotOK(t, err)
	forecast, err := q.app.Forecast(ctx, q.owner)
	snapshotOK(t, err)
	calendar, err := q.app.Calendar(ctx, q.owner, snapshotDate(t, "2026-12-17"), snapshotDate(t, "2026-12-18"))
	snapshotOK(t, err)
	if s.Balance.Estimated.Amount != ui.ComputedBalance.Amount || s.Forecast == nil || s.Forecast.MoneyForLife.Amount != forecast.MoneyForLife.Amount || s.Cashflow[1].ExpectedBalance.Amount != calendar.Days[1].ExpectedBalance.Amount {
		t.Fatal("snapshot diverges from UI")
	}
	q.anchor(17000, q.now)
	s = q.read("2026-12-17", "2026-12-18")
	q.balance(s, 17000, 17000)
	if len(s.Operations) != 1 || s.Balance.AnchorAt == nil || !s.Balance.AnchorAt.Equal(q.now) {
		t.Fatal("reconciliation replaced history")
	}
}

func TestBusinessAssistantMovedDeletedAndLegacyFacts(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := context.Background()
	moved := q.event("2026-12-15", domain.EventKindExpense, 2000, nil, "move")
	when := snapshotTime(t, "2026-12-16T21:00:00Z")
	q.change(moved, domain.OccurrenceConfirmed, &when, nil)
	snapshotOK(t, q.app.DeleteEvent(ctx, q.owner, moved.ID))
	// Insert the migrated standalone representation independently of snapshot code.
	db, err := sql.Open("sqlite", q.path)
	snapshotOK(t, err)
	defer db.Close()
	legacy := uuid.New()
	_, err = db.Exec("INSERT INTO legacy_facts(id,user_id,effective_at,sequence,kind,amount,comment) VALUES(?,?,?,?,?,?,?)", legacy, q.owner, "2026-12-17T09:00:00Z", 99, "INCOME", 8000, "legacy migrated fact")
	snapshotOK(t, err)
	old := q.read("2026-12-15", "2026-12-16")
	if len(old.Operations) != 0 || len(old.Plans) != 0 {
		t.Fatalf("moved fact duplicated on scheduled date: %+v", old)
	}
	s := q.read("2026-12-17", "2026-12-17")
	if len(s.Operations) != 2 || len(s.Plans) != 0 {
		t.Fatalf("facts: %+v", s.Operations)
	}
	a, b := s.Operations[0], s.Operations[1]
	if a.OccurrenceID != moved.ID.String()+":2026-12-15" || a.ScheduledDate != "2026-12-15" || !a.SeriesDeleted || a.EffectiveAt == nil || !a.EffectiveAt.Equal(when) || a.Amount.Amount != 2000 || a.Status != domain.OccurrenceConfirmed {
		t.Fatalf("moved: %+v", a)
	}
	if b.OccurrenceID != "legacy:"+legacy.String() || b.Amount.Amount != 8000 || b.Kind != domain.EventKindIncome || b.Status != domain.OccurrenceConfirmed {
		t.Fatalf("legacy: %+v", b)
	}
}

func TestBusinessAssistantUnanchoredSalaryStatusAndIsolation(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := context.Background()
	categories, err := q.app.ListCategories(ctx, q.owner)
	snapshotOK(t, err)
	var salary *uuid.UUID
	for _, c := range categories {
		if c.SystemCode != nil && *c.SystemCode == "SALARY" {
			id := c.ID
			salary = &id
		}
	}
	if salary == nil {
		t.Fatal("salary category absent")
	}
	q.event("2026-12-17", domain.EventKindIncome, 100, salary, "overdue")
	q.event("2026-12-18", domain.EventKindIncome, 900, nil, "Зарплата")
	cancelled := q.event("2026-12-19", domain.EventKindIncome, 500, salary, "cancelled")
	q.change(cancelled, domain.OccurrenceCancelled, nil, nil)
	first := q.event("2026-12-20", domain.EventKindIncome, 30000, salary, "first")
	q.event("2026-12-21", domain.EventKindIncome, 45000, salary, "second")
	other, _, err := q.app.Login(ctx, "foreign QA")
	snapshotOK(t, err)
	_, err = q.app.CreateEvent(ctx, domain.FinancialEvent{UserID: other.ID, Kind: domain.EventKindIncome, Amount: domain.Rub(999999), Comment: "foreign", Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: snapshotDate(t, "2026-12-19")}})
	snapshotOK(t, err)
	s := q.read("2026-12-17", "2026-12-21")
	if s.Version != 1 || s.Timezone != "Europe/Moscow" || !s.AsOf.Equal(q.now) || s.Capabilities.Accounts != "aggregate_only" || s.Capabilities.Writes || s.Capabilities.Savings || s.Capabilities.Transfers || s.Capabilities.CreditAccounts || !s.Capabilities.RecurringPlans || s.Accounts == nil || len(s.Accounts) != 0 {
		t.Fatalf("metadata %+v", s)
	}
	if s.Balance.Status != "ANCHOR_REQUIRED" || s.Balance.Actual != nil || s.Balance.Estimated != nil || s.Balance.AnchorAt != nil || s.Forecast != nil || len(s.Operations) != 0 || len(s.Plans) != 5 {
		t.Fatalf("unanchored %+v", s)
	}
	for _, d := range s.Cashflow {
		if d.ExpectedBalance != nil || d.MoneyForLife != nil {
			t.Fatal("invented unanchored numeric value")
		}
	}
	if !s.Plans[0].Overdue || s.Plans[2].Status != domain.OccurrenceCancelled || s.Plans[2].Overdue || s.NextSalary == nil || s.NextSalary.OccurrenceID != first.ID.String()+":2026-12-20" || s.NextSalary.Amount.Amount != 30000 {
		t.Fatalf("plans/salary %+v", s)
	}
	short := q.read("2026-12-17", "2026-12-19")
	if short.NextSalary != nil {
		t.Fatal("salary outside range")
	}
	q.change(first, domain.OccurrenceCancelled, nil, nil)
	s = q.read("2026-12-17", "2026-12-21")
	if s.NextSalary == nil || s.NextSalary.Date != "2026-12-21" || s.NextSalary.Amount.Amount != 45000 {
		t.Fatal("next salary did not advance")
	}
	raw, err := json.Marshal(s)
	snapshotOK(t, err)
	var wire map[string]json.RawMessage
	snapshotOK(t, json.Unmarshal(raw, &wire))
	if string(wire["accounts"]) != "[]" || string(wire["forecast"]) != "null" || string(wire["operations"]) != "[]" {
		t.Fatal("nullable/empty wire contract")
	}
}

func TestBusinessAssistantSnapshotUsesOneCapturedState(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := context.Background()
	q.anchor(20000, q.now.Add(-time.Hour))
	e := q.event("2026-12-18", domain.EventKindExpense, 2000, nil, "concurrent")
	writer, err := sqlite.Open(q.path)
	snapshotOK(t, err)
	defer writer.Close()
	changes := service.New(writer)
	changes.Now = func() time.Time { return q.now }
	calls := 0
	// Now is called after the read transaction. Commit a change through another Store
	// at that exact boundary and verify all sections still describe the earlier state.
	q.app.Now = func() time.Time {
		calls++
		if calls == 1 {
			at := q.now
			_, err := changes.ChangeOccurrence(ctx, q.owner, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, EffectiveAt: &at})
			snapshotOK(t, err)
			_, err = changes.SetAnchor(ctx, q.owner, 17000, q.now)
			snapshotOK(t, err)
		}
		return q.now
	}
	s := q.read("2026-12-18", "2026-12-18")
	q.balance(s, 20000, 20000)
	if calls != 1 || len(s.Operations) != 0 || len(s.Plans) != 1 || s.Forecast == nil || s.Forecast.CurrentBalance.Amount != 20000 {
		t.Fatalf("mixed snapshot calls=%d %+v", calls, s)
	}
	q.app.Now = func() time.Time { return q.now }
	next := q.read("2026-12-18", "2026-12-18")
	q.balance(next, 17000, 17000)
	if len(next.Operations) != 1 || len(next.Plans) != 0 {
		t.Fatal("subsequent snapshot missed committed changes")
	}
}

func TestBusinessAssistantRangeAndOverflow(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := context.Background()
	from := snapshotDate(t, "2026-01-01")
	s, err := q.app.AssistantSnapshot(ctx, q.owner, from, from.AddDays(365))
	snapshotOK(t, err)
	if len(s.Cashflow) != 366 {
		t.Fatalf("inclusive length %d", len(s.Cashflow))
	}
	for _, r := range [][2]domain.CalendarDate{{from, from.AddDays(366)}, {from.AddDays(1), from}, {domain.CalendarDate{}, from}} {
		if _, err = q.app.AssistantSnapshot(ctx, q.owner, r[0], r[1]); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid range: %v", err)
		}
	}
	q.anchor(domain.MaxMoney, q.now.Add(-time.Hour))
	q.event("2026-12-19", domain.EventKindIncome, 1, nil, "forecast overflow")
	if s, err = q.app.AssistantSnapshot(ctx, q.owner, snapshotDate(t, "2026-12-18"), snapshotDate(t, "2026-12-19")); err == nil || s.Version != 0 {
		t.Fatalf("overflow yielded partial snapshot: %+v err=%v", s, err)
	}
}
