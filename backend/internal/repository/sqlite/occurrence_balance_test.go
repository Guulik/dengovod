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
			writer := s
			at := today
			if tc.stale {
				// This writer's request predates the other connection's expense.
				writer, err = Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
				at = today.Add(-time.Nanosecond)
			}
			before := legacySavingsRows(t, s)
			for range 2 {
				_, err = writer.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrencePlanned, Now: at})
				if tc.amount == domain.MaxMoney {
					requireLegacySavingsRollback(t, s, before, err)
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if writer != s {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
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
	s.now = func() time.Time { return today.AddDate(0, 0, 1) }
	expense := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
	postBalanceEvent(t, s, expense, ledgerNow)
	income := ledgerEvent(t, s, u, domain.EventKindIncome, 1)
	// A second writer paid yesterday's plan at midnight. Removing the fact
	// also removes its timestamp from the snapshot of remaining postings.
	at := today
	if _, err := s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{
		Status: domain.OccurrenceConfirmed, Now: today, EffectiveAt: &at,
	}); err != nil {
		t.Fatal(err)
	}
	before := legacySavingsRows(t, s)
	_, err := s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate, domain.OccurrenceChange{
		Status: domain.OccurrencePlanned, Now: today.Add(-time.Nanosecond),
	})
	requireLegacySavingsRollback(t, s, before, err)
	checkEstimate(t, s, u, today, -domain.MaxMoney)
}
