package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func balanceEvent(t *testing.T, s *Store, u domain.User, at time.Time, kind domain.EventKind, amount int64) domain.FinancialEvent {
	t.Helper()
	e := domain.FinancialEvent{
		ID: uuid.New(), UserID: u.ID, Kind: kind, Necessity: domain.NecessityRequired,
		Amount: domain.Rub(amount), CreatedAt: at, UpdatedAt: at,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: domain.DateFromTime(at)},
	}
	if err := s.CreateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	return e
}

func postBalanceEvent(t *testing.T, s *Store, e domain.FinancialEvent, at time.Time) {
	t.Helper()
	if _, err := s.ChangeOccurrence(t.Context(), e.UserID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: at}); err != nil {
		t.Fatal(err)
	}
}

func checkEstimate(t *testing.T, s *Store, u domain.User, at time.Time, want int64) {
	t.Helper()
	snap, err := s.FinancialSnapshot(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := forecast.EstimatedBalance(t.Context(), forecast.FromSnapshot(snap, at))
	if err != nil || got.Amount != want {
		t.Fatalf("estimated balance: got %d, %v; want %d", got.Amount, err, want)
	}
}

func TestOccurrenceBalanceUndoAtLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		amount int64
		stale  bool
	}{
		{"overflow", domain.MaxMoney, false},
		{"one kopeck less", domain.MaxMoney - 1, false},
		{"later posting already committed", domain.MaxMoney, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "balance.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.now = func() time.Time { return ledgerNow }
			u := savingsProfile(t, s, "synthetic")
			ledgerAnchor(t, s, u, 0, ledgerNow)
			if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
				t.Fatal(err)
			}
			income := ledgerEvent(t, s, u, domain.EventKindIncome, 1)
			postBalanceEvent(t, s, income, ledgerNow)
			today := domain.DateFromTime(ledgerNow).AddDays(1).Time()
			expense := balanceEvent(t, s, u, today, domain.EventKindExpense, tc.amount)
			postBalanceEvent(t, s, expense, today)
			checkEstimate(t, s, u, today, -tc.amount)
			at := today
			if tc.stale {
				at = today.Add(-time.Nanosecond)
			}
			s.now = func() time.Time { return at }
			before := legacySavingsRows(t, s)
			for range 2 {
				_, err = s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrencePlanned, Now: at})
				if tc.amount == domain.MaxMoney {
					requireLegacySavingsRollback(t, s, before, err)
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			checkEstimate(t, reopened, u, today, -domain.MaxMoney)
			after := legacySavingsRows(t, reopened)
			if tc.amount == domain.MaxMoney && !reflect.DeepEqual(before, after) {
				t.Fatal("rollback did not survive reopening")
			}
			if tc.amount != domain.MaxMoney && (len(after["occurrence_states"]) != 1 || len(after["occurrence_unconfirmations"]) != 1) {
				t.Fatal("undo did not remove just the income")
			}
		})
	}
}

func TestOccurrenceBalanceConfirmAtMidnight(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 0, ledgerNow)
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	today := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	s.now = func() time.Time { return today.Add(-time.Nanosecond) }
	expense := balanceEvent(t, s, u, today, domain.EventKindExpense, domain.MaxMoney)
	before := legacySavingsRows(t, s)
	_, err := s.ChangeOccurrence(t.Context(), u.ID, expense.ID, expense.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: today})
	requireLegacySavingsRollback(t, s, before, err)
	checkEstimate(t, s, u, today, -1)
	ledgerAnchor(t, s, u, 0, today)
	postBalanceEvent(t, s, expense, today)
	checkEstimate(t, s, u, today, -domain.MaxMoney)
}

func TestOccurrenceBalanceUnknown(t *testing.T) {
	s, u := ledgerStore(t)
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
	for _, status := range []domain.OccurrenceStatus{domain.OccurrenceConfirmed, domain.OccurrencePlanned} {
		if _, err := s.ChangeOccurrence(t.Context(), u.ID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: status, Now: ledgerNow}); err != nil {
			t.Fatal(err)
		}
		snap, err := s.FinancialSnapshot(t.Context(), u.ID)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = forecast.EstimatedBalance(t.Context(), forecast.FromSnapshot(snap, ledgerNow))
		if !errors.Is(err, domain.ErrAnchorRequired) {
			t.Fatalf("lost unknown balance: %v", err)
		}
	}
}

func TestOccurrenceBalanceRemovingLatestPosting(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 0, ledgerNow)
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	today := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	s.now = func() time.Time { return ledgerNow }
	expense := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
	postBalanceEvent(t, s, expense, ledgerNow)
	s.now = func() time.Time { return today }
	income := ledgerEvent(t, s, u, domain.EventKindIncome, 1)
	// A second writer paid yesterday's plan at midnight. Removing the fact
	// also removes its timestamp from the snapshot of remaining postings.
	if _, err := s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{
		Status: domain.OccurrenceConfirmed, Now: today, EffectiveAt: &today,
	}); err != nil {
		t.Fatal(err)
	}
	// The writer's clock alone must not be needed to find the removed fact.
	s.now = func() time.Time { return today.Add(-time.Nanosecond) }
	before := legacySavingsRows(t, s)
	_, err := s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{
		Status: domain.OccurrencePlanned, Now: today.Add(-time.Nanosecond),
	})
	requireLegacySavingsRollback(t, s, before, err)
	checkEstimate(t, s, u, today, -domain.MaxMoney)
}

func TestOccurrenceBalanceConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writers.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	u := savingsProfile(t, a, "simultaneous")
	ledgerAnchor(t, a, u, 0, ledgerNow)
	if err := a.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	income := ledgerEvent(t, a, u, domain.EventKindIncome, 1)
	postBalanceEvent(t, a, income, ledgerNow)
	today := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	expense := balanceEvent(t, a, u, today, domain.EventKindExpense, domain.MaxMoney)
	ctx := t.Context()
	start := make(chan struct{})
	undo, confirm := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := a.ChangeOccurrence(ctx, u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrencePlanned, Now: today.Add(-time.Nanosecond)})
		undo <- err
	}()
	go func() {
		<-start
		_, err := b.ChangeOccurrence(ctx, u.ID, expense.ID, expense.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: today})
		confirm <- err
	}()
	close(start)
	undoErr, confirmErr := <-undo, <-confirm
	if undoErr == nil {
		requireSavingsCode(t, confirmErr, "CALCULATION_OVERFLOW")
		checkEstimate(t, b, u, today, -1)
	} else {
		requireSavingsCode(t, undoErr, "CALCULATION_OVERFLOW")
		if confirmErr != nil {
			t.Fatal(confirmErr)
		}
		checkEstimate(t, a, u, today, -domain.MaxMoney)
	}
}

func TestOccurrenceBalanceKeepsPlanChangesAndResetsOldReserve(t *testing.T) {
	s, u := ledgerStore(t)
	start := ledgerNow.AddDate(0, 0, -4)
	ledgerAnchor(t, s, u, 0, start)
	rule := domain.DayCostOverride{
		ID: uuid.New(), UserID: u.ID, DateFrom: domain.DateFromTime(start), DateTo: domain.DateFromTime(ledgerNow).AddDays(-1),
		DailyAmount: domain.Rub(domain.MaxMoney), CreatedAt: start,
	}
	if err := s.CreateOverride(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	plan := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
	for _, status := range []domain.OccurrenceStatus{domain.OccurrenceCancelled, domain.OccurrencePlanned, domain.OccurrencePlanned} {
		if _, err := s.ChangeOccurrence(t.Context(), u.ID, plan.ID, plan.Recurrence.StartDate, domain.OccurrenceChange{Status: status, Now: ledgerNow}); err != nil {
			t.Fatal(err)
		}
	}
	ledgerAnchor(t, s, u, 0, ledgerNow)
	balanceEvent(t, s, u, ledgerNow.AddDate(0, 0, 1), domain.EventKindExpense, domain.MaxMoney)
	postBalanceEvent(t, s, plan, ledgerNow)
	checkEstimate(t, s, u, ledgerNow, -domain.MaxMoney)
	before := legacySavingsRows(t, s)
	postBalanceEvent(t, s, plan, ledgerNow)
	different := ledgerNow.Add(-time.Second)
	_, err := s.ChangeOccurrence(t.Context(), u.ID, plan.ID, plan.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, EffectiveAt: &different, Now: ledgerNow})
	if !errors.Is(err, domain.ErrConflict) || !reflect.DeepEqual(before, legacySavingsRows(t, s)) {
		t.Fatal("replay or conflict changed the confirmation")
	}
}

func TestOccurrenceBalanceWaitingAcrossMidnight(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 0, ledgerNow)
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	requested := midnight.Add(-time.Nanosecond)
	calls := 0
	s.now = func() time.Time {
		calls++
		if s.db.Stats().InUse != 1 {
			t.Fatal("clock sampled outside the writer transaction")
		}
		return midnight
	}
	e := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
	change := domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: requested}
	before := legacySavingsRows(t, s)
	_, err := s.ChangeOccurrence(t.Context(), u.ID, e.ID, e.Recurrence.StartDate, change)
	requireLegacySavingsRollback(t, s, before, err)
	if calls != 1 {
		t.Fatalf("writer clock sampled %d times", calls)
	}
	checkEstimate(t, s, u, midnight, -1)

	// A representable confirmation retains the request's original execution time.
	e.Amount = domain.Rub(domain.MaxMoney - 1)
	if err := s.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	got, err := s.ChangeOccurrence(t.Context(), u.ID, e.ID, e.Recurrence.StartDate, change)
	if err != nil || got.EffectiveAt == nil || !got.EffectiveAt.Equal(requested) {
		t.Fatalf("changed execution time: %v, %v", got.EffectiveAt, err)
	}
	checkEstimate(t, s, u, midnight, -domain.MaxMoney)
}
