package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func legacySavingsRows(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	version, err := schemaVersion(t.Context(), s.db)
	if err != nil {
		t.Fatal(err)
	}
	image := make(map[string][]string)
	for _, table := range []string{
		"anchors", "settings", "base_day_cost_history", "day_cost_overrides", "financial_events",
		"occurrence_states", "occurrence_unconfirmations", "savings_pockets",
		"ledger_clock", "financial_versions", "savings_commands", "savings_transfers",
	} {
		columns := "*"
		if table == "financial_events" && version < 10 {
			columns = "*,NULL AS date_to,NULL AS amount_min"
		}
		image[table] = snapshot(t, s.db, "SELECT "+columns+" FROM "+table+" ORDER BY rowid")
	}
	return image
}

func requireLegacySavingsRollback(t *testing.T, s *Store, before map[string][]string, err error) {
	t.Helper()
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	for table, rows := range legacySavingsRows(t, s) {
		if !reflect.DeepEqual(before[table], rows) {
			t.Errorf("failed legacy write changed %s", table)
		}
	}
}

func legacyOneKopeckOverride(owner uuid.UUID) domain.DayCostOverride {
	day := domain.DateFromTime(ledgerNow)
	return domain.DayCostOverride{
		ID: uuid.New(), UserID: owner, DateFrom: day, DateTo: day,
		DailyAmount: domain.Rub(1), CreatedAt: ledgerNow,
	}
}

func TestSavingsLegacyOverflowBeforeFirstTransfer(t *testing.T) {
	for _, operation := range []string{"CreateOverride", "CreateAnchor"} {
		t.Run(operation, func(t *testing.T) {
			s, u := ledgerStore(t)
			ctx := t.Context()
			now := ledgerNow
			s.now = func() time.Time { return now }
			storeSavingsGoal(t, s, u.ID, "Empty")
			anchor := domain.BalanceAnchor{
				ID: uuid.New(), UserID: u.ID, Amount: domain.Rub(0),
				AnchoredAt: ledgerNow.Add(-time.Hour), CreatedAt: ledgerNow,
			}
			rule := legacyOneKopeckOverride(u.ID)
			// Only the second of the two writes makes the completed day
			// subtract another kopeck from the known lower bound.
			if operation == "CreateOverride" {
				storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, AnchoredAt: &anchor.AnchoredAt})
			} else if err := s.CreateOverride(ctx, rule); err != nil {
				t.Fatal(err)
			}
			e := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
			fact, err := s.ChangeOccurrence(ctx, u.ID, e.ID, e.Recurrence.StartDate,
				domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: ledgerNow})
			if err != nil || fact.CountsTowardDayBudget {
				t.Fatalf("expected unmarked expense: %v", err)
			}
			now = domain.DateFromTime(ledgerNow).AddDays(1).Time()
			state := storeSavingsState(t, s, u.ID, now)
			before := legacySavingsRows(t, s)
			if len(before["savings_transfers"]) != 0 || len(state.Goals) != 1 {
				t.Fatal("expected a goal without transfers")
			}
			if operation == "CreateOverride" {
				if state.Free == nil || *state.Free != -domain.MaxMoney {
					t.Fatal("expected free funds at the lower bound")
				}
				rule.CreatedAt = now
				err = s.CreateOverride(ctx, rule)
			} else {
				if state.Free != nil {
					t.Fatal("expected an unknown balance before the first anchor")
				}
				anchor.CreatedAt = now
				requireSavingsCode(t, s.CreateAnchor(ctx, anchor), "SCOPE_REQUIRED")
				if !reflect.DeepEqual(before, legacySavingsRows(t, s)) {
					t.Fatal("ambiguous reconciliation changed savings")
				}
				_, err = s.ApplySavings(ctx, u.ID, savings.Command{
					ID: uuid.New(), Kind: savings.KindReconcile, ExpectedVersion: state.Version, AnchoredAt: &anchor.AnchoredAt,
				}, s.now)
			}
			requireLegacySavingsRollback(t, s, before, err)
		})
	}
}

func TestSavingsLegacyConfirmationCrossesMidnightBeforeWriterLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "midnight.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u := savingsProfile(t, s, "midnight")
	s.now = func() time.Time { return ledgerNow }
	a := storeSavingsGoal(t, s, u.ID, "A")
	b := storeSavingsGoal(t, s, u.ID, "B")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile})
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 1})
	e := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
	midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	requested := midnight.Add(-time.Nanosecond)
	prior := storeSavingsState(t, s, u.ID, requested)
	next := storeSavingsState(t, s, u.ID, midnight)
	if prior.Free == nil || *prior.Free != 0 || next.Free == nil || *next.Free != -1 {
		t.Fatal("expected one kopeck reserved only after midnight")
	}

	before := legacySavingsRows(t, s)
	probe := migrationDB(t, path)
	execSQL(t, probe, "PRAGMA busy_timeout=0")
	calls := 0
	s.now = func() time.Time {
		calls++
		// A second connection cannot acquire the writer lock while the
		// first one samples its clock. No waiting or wall-clock timing.
		_, err := probe.Exec("BEGIN IMMEDIATE")
		if err == nil {
			execSQL(t, probe, "ROLLBACK")
			t.Fatal("clock sampled outside the writer lock")
		}
		var busy *driver.Error
		if !errors.As(err, &busy) || busy.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("unexpected lock probe error: %v", err)
		}
		return midnight
	}
	_, err = s.ChangeOccurrence(t.Context(), u.ID, e.ID, e.Recurrence.StartDate,
		domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: requested})
	requireLegacySavingsRollback(t, s, before, err)
	if calls != 1 {
		t.Fatalf("writer clock sampled %d times, want once", calls)
	}
}
