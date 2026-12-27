package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func TestSavingsMigrationChecksBeforeCommit(t *testing.T) {
	for _, tc := range []struct{ name, change, want string }{
		{"checksum", "UPDATE schema_migrations SET checksum='changed' WHERE version=5", "history"},
		{"missing free", "DELETE FROM savings_pockets", "initialization"},
		{"missing revision", "DELETE FROM financial_versions", "initialization"},
		{"extra goal", "INSERT INTO savings_pockets(user_id,kind,name) SELECT id,'GOAL','extra' FROM users", "initialization"},
		{"changed history", "UPDATE anchors SET amount=amount+1 WHERE sequence=1", "changed"},
		{"changed plan without anchor", "UPDATE financial_events SET comment='changed'", "changed"},
		{"lost unknown balance", "INSERT INTO anchors SELECT '22222222-2222-4222-8222-222222222222',id,0,created_at,created_at,3 FROM users WHERE login='unknown'", "changed"},
		{"dataset", "UPDATE dataset_identity SET dataset_id='22222222-2222-4222-8222-222222222222'", "changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := savingsVersionFour(t, filepath.Join(t.TempDir(), "validate.db"))
			a := savingsProfile(t, s, "known")
			b := savingsProfile(t, s, "unknown")
			ledgerAnchor(t, s, a, 123, ledgerNow.Add(-time.Hour))
			ledgerAnchor(t, s, a, 456, ledgerNow)
			ledgerEvent(t, s, b, domain.EventKindExpense, 100)
			execSQL(t, s.db, "CREATE TRIGGER mutate_005 AFTER INSERT ON schema_migrations WHEN NEW.version=5 BEGIN "+tc.change+"; END")
			const data = `SELECT * FROM schema_migrations ORDER BY version`
			history := snapshot(t, s.db, data)
			id, err := s.DatasetID(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			err = applyMigrations(t.Context(), s.db, migrations)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q before commit, got %v", tc.want, err)
			}
			if !reflect.DeepEqual(history, snapshot(t, s.db, data)) ||
				len(snapshot(t, s.db, "SELECT name FROM sqlite_schema WHERE name LIKE 'savings_%' OR name='financial_versions'")) != 0 {
				t.Fatal("failed verification committed schema or metadata")
			}
			if got, err := s.DatasetID(t.Context()); err != nil || got != id {
				t.Fatal("dataset changed on rollback")
			}
			execSQL(t, s.db, "DROP TRIGGER mutate_005")
			if err := applyMigrations(t.Context(), s.db, migrations); err != nil {
				t.Fatal(err)
			}
			if ledgerBalance(t, s, a) != 456 {
				t.Fatal("known balance changed")
			}
			unknown, err := s.FinancialSnapshot(t.Context(), b.ID)
			if err != nil || len(unknown.Anchors) != 0 || len(unknown.Events) != 1 || unknown.Events[0].Comment != "" {
				t.Fatal("unknown profile changed on rollback")
			}
		})
	}
}

func TestSavingsMigrationRejectsDamagedHistory(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"plan without anchor", "UPDATE financial_events SET amount=9007199254740992"},
		{"day cost", "UPDATE base_day_cost_history SET amount=9007199254740992"},
		{"legacy fact", "UPDATE legacy_facts SET amount=9007199254740992"},
		{"posted income overflows before later anchor", "UPDATE anchors SET amount=9007199254740991 WHERE sequence=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := savingsVersionFour(t, filepath.Join(t.TempDir(), "corrupt.db"))
			a := savingsProfile(t, s, "known")
			b := savingsProfile(t, s, "unknown")
			ledgerEvent(t, s, b, domain.EventKindExpense, 1)
			now := time.Now().UTC()
			ledgerAnchor(t, s, a, 100, now.AddDate(0, 0, -4))
			ledgerAnchor(t, s, a, 200, now.AddDate(0, 0, -1))
			if _, err := s.db.Exec(`INSERT INTO legacy_facts(id,user_id,effective_at,sequence,kind,amount,comment)
 VALUES(?,?,?,3,'INCOME',1,'')`, uuid.New(), a.ID, now.AddDate(0, 0, -3)); err != nil {
				t.Fatal(err)
			}
			execSQL(t, s.db, "UPDATE ledger_clock SET value=3")
			execSQL(t, s.db, tc.change)
			err := applyMigrations(t.Context(), s.db, migrations)
			var de *domain.DomainError
			if !errors.As(err, &de) || de.Code != "CALCULATION_OVERFLOW" {
				t.Fatalf("expected overflow diagnosis, got %v", err)
			}
			if len(snapshot(t, s.db, "SELECT version FROM schema_migrations")) != 4 ||
				len(snapshot(t, s.db, "SELECT name FROM sqlite_schema WHERE name='savings_pockets'")) != 0 {
				t.Fatal("migration committed despite corrupt ledger")
			}
		})
	}
}

func TestSavingsMigrationRejectsOrphan(t *testing.T) {
	s := savingsVersionFour(t, filepath.Join(t.TempDir(), "orphan.db"))
	execSQL(t, s.db, `PRAGMA foreign_keys=OFF;
 INSERT INTO base_day_cost_history(user_id,effective_from,amount) VALUES('orphan','0001-01-01',10);
 PRAGMA foreign_keys=ON;`)
	if err := applyMigrations(t.Context(), s.db, migrations); err == nil || !strings.Contains(err.Error(), "foreign key") {
		t.Fatalf("expected foreign key diagnosis, got %v", err)
	}
	if len(snapshot(t, s.db, "SELECT version FROM schema_migrations")) != 4 {
		t.Fatal("version 005 committed")
	}
}

func TestSavingsMigrationRejectsCrossOwnerFact(t *testing.T) {
	s := savingsVersionFour(t, filepath.Join(t.TempDir(), "owner.db"))
	a, b := savingsProfile(t, s, "a"), savingsProfile(t, s, "b")
	e := ledgerEvent(t, s, a, domain.EventKindExpense, 100)
	if _, err := s.ChangeOccurrence(t.Context(), a.ID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: ledgerNow}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE occurrence_states SET user_id=? WHERE event_id=?", b.ID, e.ID); err != nil {
		t.Fatal(err)
	}
	if err := applyMigrations(t.Context(), s.db, migrations); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("expected owner mismatch, got %v", err)
	}
	if len(snapshot(t, s.db, "SELECT version FROM schema_migrations")) != 4 {
		t.Fatal("version 005 committed")
	}
}

// A legal MaxMoney rate can overflow a multi-day estimate without damaging
// any stored amount or posted balance. A later anchor resets that reserve.
func TestSavingsMigrationPreservesReserveOverflow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reconcile bool
	}{
		{"past overflow before later anchor", true},
		{"current overflow", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := savingsVersionFour(t, filepath.Join(t.TempDir(), "reserve.db"))
			legacy := savingsProfile(t, s, "legacy")
			healthy := savingsProfile(t, s, "healthy")
			today := domain.DateFromTime(time.Now())
			start := today.AddDays(-10)
			ledgerAnchor(t, s, healthy, 42, start.Time())
			ledgerAnchor(t, s, legacy, 10_000, start.Time())
			rule := domain.DayCostOverride{
				ID: uuid.New(), UserID: legacy.ID, DateFrom: start.AddDays(1), DateTo: today.AddDays(-1),
				DailyAmount: domain.Rub(domain.MaxMoney), CreatedAt: start.Time(),
			}
			if err := s.CreateOverride(ctx, rule); err != nil {
				t.Fatal(err)
			}
			if tc.reconcile {
				ledgerAnchor(t, s, legacy, 20_000, today.Time())
			}
			check := func() {
				t.Helper()
				a, err := s.FinancialSnapshot(ctx, legacy.ID)
				if err != nil {
					t.Fatal(err)
				}
				_, _, err = forecast.EstimatedBalance(ctx, forecast.FromSnapshot(a, today.AddDays(-1).Time()))
				requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
				balance, _, err := forecast.EstimatedBalance(ctx, forecast.FromSnapshot(a, today.Time()))
				if tc.reconcile {
					if err != nil || balance.Amount != 20_000 {
						t.Fatalf("later anchor: %v, %v", balance, err)
					}
				} else {
					requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
				}
				b, err := s.FinancialSnapshot(ctx, healthy.ID)
				if err != nil {
					t.Fatal(err)
				}
				balance, _, err = forecast.EstimatedBalance(ctx, forecast.FromSnapshot(b, today.Time()))
				if err != nil || balance.Amount != 42 {
					t.Fatalf("healthy profile: %v, %v", balance, err)
				}
			}
			check()
			if !tc.reconcile {
				// The upgrade must not silently "repair" a prior error.
				execSQL(t, s.db, `CREATE TRIGGER reset_reserve AFTER INSERT ON schema_migrations WHEN NEW.version=5
 BEGIN UPDATE day_cost_overrides SET daily_amount=0; END`)
				if err := applyMigrations(ctx, s.db, migrations); err == nil || !strings.Contains(err.Error(), "changed") {
					t.Fatalf("expected changed reserve to abort migration, got %v", err)
				}
				check()
				execSQL(t, s.db, "DROP TRIGGER reset_reserve")
			}
			if err := applyMigrations(ctx, s.db, migrations); err != nil {
				t.Fatal(err)
			}
			savingsFreeID(t, s, healthy.ID)
			savingsFreeID(t, s, legacy.ID)
			check()
		})
	}
}

func TestSavingsMigrationDigestDistinguishesEstimateOutcomes(t *testing.T) {
	ctx := t.Context()
	s := savingsVersionFour(t, filepath.Join(t.TempDir(), "estimates.db"))
	u := savingsProfile(t, s, "estimates")
	day := domain.DateFromTime(ledgerNow)
	ledgerAnchor(t, s, u, 0, day.Time())
	if err := s.CreateOverride(ctx, domain.DayCostOverride{
		ID: uuid.New(), UserID: u.ID, DateFrom: day, DateTo: day.AddDays(1),
		DailyAmount: domain.Rub(domain.MaxMoney), CreatedAt: day.Time(),
	}); err != nil {
		t.Fatal(err)
	}
	// Keep the snapshot identical and change only the estimate instant.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	results := map[string]bool{}
	for _, at := range []time.Time{day.Time().Add(-time.Nanosecond), day.Time(), day.AddDays(2).Time()} {
		digest, err := savingsMigrationDigest(ctx, tx, at, false)
		if err != nil {
			t.Fatal(err)
		}
		results[string(digest)] = true
	}
	if len(results) != 3 {
		t.Fatal("unknown, zero and reserve overflow must remain distinct")
	}
}
