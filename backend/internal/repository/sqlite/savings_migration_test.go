package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func savingsVersionFour(t *testing.T, path string) *Store {
	t.Helper()
	db := migrationDB(t, path)
	execSQL(t, db, "PRAGMA foreign_keys=ON")
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 5 || items[4].name != "005_savings_goals.sql" {
		t.Fatal("expected 005_savings_goals.sql after dataset identity")
	}
	for range 4 {
		if _, err := applyNextMigration(t.Context(), db, items[:4]); err != nil {
			t.Fatal(err)
		}
	}
	return &Store{db: db}
}

func savingsProfile(t *testing.T, s *Store, login string) domain.User {
	t.Helper()
	u, err := s.ProvisionUser(t.Context(), login)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func savingsFreeID(t *testing.T, s *Store, owner uuid.UUID) uuid.UUID {
	t.Helper()
	var free uuid.UUID
	err := s.db.QueryRowContext(t.Context(), `SELECT id FROM savings_pockets
 WHERE user_id=? AND kind='FREE' AND archived_at IS NULL`, owner).Scan(&free)
	if err != nil || free == uuid.Nil {
		t.Fatalf("missing free pocket: %v", err)
	}
	return free
}

func TestSavingsMigrationPreservesProfilesAndRestoredBackup(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.db")
	old := savingsVersionFour(t, path)
	known := savingsProfile(t, old, "known")
	unknown := savingsProfile(t, old, "unknown")
	ledgerAnchor(t, old, known, 100_000, ledgerNow)
	expense := ledgerEvent(t, old, known, domain.EventKindExpense, 10_000)
	if _, err := old.ChangeOccurrence(ctx, known.ID, expense.ID, expense.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: ledgerNow}); err != nil {
		t.Fatal(err)
	}
	ledgerEvent(t, old, unknown, domain.EventKindExpense, 50_000)
	execSQL(t, old.db, "UPDATE settings SET needs_balance_review=1")
	dataset, err := old.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const priorVersions = "SELECT * FROM schema_migrations WHERE version<=4 ORDER BY version"
	history := snapshot(t, old.db, priorVersions)
	before := map[uuid.UUID]domain.FinancialSnapshot{}
	for _, u := range []domain.User{known, unknown} {
		before[u.ID], err = old.FinancialSnapshot(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(restored, backup, 0600); err != nil {
		t.Fatal(err)
	}

	var firstFree uuid.UUID
	for _, file := range []string{path, path, restored} {
		s, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.DatasetID(ctx); err != nil || got != dataset {
			t.Fatal("dataset identity changed")
		}
		if !reflect.DeepEqual(history, snapshot(t, s.db, priorVersions)) {
			t.Fatal("migration history was rewritten")
		}
		if len(snapshot(t, s.db, "SELECT version FROM schema_migrations WHERE version=5")) != 1 {
			t.Fatal("missing version 005")
		}
		if len(snapshot(t, s.db, "SELECT id FROM savings_pockets")) != 2 || len(snapshot(t, s.db, "SELECT user_id FROM financial_versions")) != 2 {
			t.Fatal("expected one free pocket and revision per profile")
		}
		if len(snapshot(t, s.db, "SELECT command_id FROM savings_commands UNION ALL SELECT command_id FROM savings_transfers")) != 0 {
			t.Fatal("migration invented commands or transfers")
		}
		for owner, previous := range before {
			free := savingsFreeID(t, s, owner)
			if owner == known.ID && file == path {
				if firstFree != uuid.Nil && firstFree != free {
					t.Fatal("reopening replaced free pocket")
				}
				firstFree = free
			}
			current, err := s.FinancialSnapshot(ctx, owner)
			if err != nil || !reflect.DeepEqual(previous, current) {
				t.Fatalf("financial snapshot changed: %v", err)
			}
			input := forecast.Input{Settings: current.Settings, Anchors: current.Anchors, Events: current.Events, Occurrences: current.Occurrences, LegacyFacts: current.LegacyFacts, Overrides: current.Overrides, DayCosts: current.DayCosts, AsOf: ledgerNow}
			balance, _, err := forecast.EstimatedBalance(ctx, input)
			if owner == unknown.ID {
				if !errors.Is(err, domain.ErrAnchorRequired) || len(current.Events) != 1 || len(current.Occurrences) != 0 {
					t.Fatal("migration turned an unknown balance or plan into a fact")
				}
			} else {
				if err != nil || balance.Amount != 90_000 || len(current.Occurrences) != 1 {
					t.Fatalf("expected one expense and 900 RUB: %v", err)
				}
				input.AsOf = ledgerNow.AddDate(0, 0, -1)
				if _, _, err := forecast.EstimatedBalance(ctx, input); !errors.Is(err, domain.ErrAnchorRequired) {
					t.Fatal("known history before first anchor")
				}
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSavingsMigrationRollsBackAndRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.db")
	old := savingsVersionFour(t, path)
	owner := savingsProfile(t, old, "retry")
	ledgerAnchor(t, old, owner, 42, ledgerNow)
	execSQL(t, old.db, `CREATE TRIGGER fail_005 BEFORE INSERT ON schema_migrations WHEN NEW.version=5
 BEGIN SELECT RAISE(ABORT,'injected 005 failure'); END`)
	const schema = "SELECT type,name,sql FROM sqlite_schema ORDER BY type,name"
	original := snapshot(t, old.db, schema)
	if err := applyMigrations(t.Context(), old.db, migrations); err == nil {
		t.Fatal("expected injected migration failure")
	}
	if !reflect.DeepEqual(original, snapshot(t, old.db, schema)) || len(snapshot(t, old.db, "SELECT version FROM schema_migrations")) != 4 {
		t.Fatal("partial schema survived rollback")
	}
	if ledgerBalance(t, old, owner) != 42 {
		t.Fatal("balance changed on rollback")
	}
	execSQL(t, old.db, "DROP TRIGGER fail_005")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	savingsFreeID(t, s, owner.ID)
	if ledgerBalance(t, s, owner) != 42 {
		t.Fatal("balance changed after retry")
	}
}

func TestSavingsMigrationNewProfilesAndRevision(t *testing.T) {
	ctx := t.Context()
	s, a := ledgerStore(t)
	b := savingsProfile(t, s, "another-owner")
	free := savingsFreeID(t, s, a.ID)
	if free == a.ID || free == savingsFreeID(t, s, b.ID) || free.Version() != 4 || free.Variant() != uuid.RFC4122 {
		t.Fatal("expected independent UUIDv4 free pockets")
	}
	if again := savingsProfile(t, s, a.Login); again.ID != a.ID || savingsFreeID(t, s, again.ID) != free {
		t.Fatal("repeat login changed the free pocket")
	}
	revision := func(id uuid.UUID) int64 {
		t.Helper()
		var n int64
		if err := s.db.QueryRowContext(ctx, "SELECT revision FROM financial_versions WHERE user_id=?", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	previous, other := revision(a.ID), revision(b.ID)
	changed := func(operation string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
		current := revision(a.ID)
		if current <= previous || revision(b.ID) != other {
			t.Fatalf("%s did not isolate and advance revision", operation)
		}
		previous = current
	}
	ledgerAnchor(t, s, a, 1000, ledgerNow)
	changed("anchor", nil)
	e := ledgerEvent(t, s, a, domain.EventKindExpense, 50)
	changed("event", nil)
	e.Comment = "synthetic"
	changed("event update", s.UpdateEvent(ctx, e))
	for _, status := range []domain.OccurrenceStatus{domain.OccurrenceConfirmed, domain.OccurrencePlanned} {
		_, err := s.ChangeOccurrence(ctx, a.ID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: status, Now: ledgerNow})
		changed(string(status), err)
	}
	changed("event deletion", s.DeleteEvent(ctx, a.ID, e.ID))
	settings, err := s.GetSettings(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	settings.BaseDayCost = domain.Rub(1)
	settings.UpdatedAt = ledgerNow
	changed("settings", s.UpdateSettings(ctx, settings))
	day := domain.DateFromTime(ledgerNow)
	override := domain.DayCostOverride{ID: uuid.New(), UserID: a.ID, DateFrom: day, DateTo: day, DailyAmount: domain.Rub(10), CreatedAt: ledgerNow}
	changed("day rule", s.CreateOverride(ctx, override))
	override.DailyAmount = domain.Rub(20)
	changed("day rule update", s.UpdateOverride(ctx, override))
	changed("day rule deletion", s.DeleteOverride(ctx, a.ID, override.ID))
	_, err = s.db.ExecContext(ctx, "UPDATE categories SET name=name||'!' WHERE user_id=?", a.ID)
	changed("categories", err)
	if _, err := s.db.ExecContext(ctx, "UPDATE financial_versions SET revision=9223372036854775807 WHERE user_id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOverride(ctx, override); err == nil {
		t.Fatal("revision overflow accepted")
	}
	if revision(a.ID) != 9223372036854775807 || len(snapshot(t, s.db, "SELECT id FROM day_cost_overrides")) != 0 {
		t.Fatal("overflow did not roll back the write")
	}
}

func TestSavingsMigrationConstraintsAfterReconnect(t *testing.T) {
	s, a := ledgerStore(t)
	b := savingsProfile(t, s, "second-owner")
	freeA, freeB := savingsFreeID(t, s, a.ID), savingsFreeID(t, s, b.ID)
	// Close the idle connection and force database/sql to create a new one
	// for every request, as can happen after a cancelled transaction.
	s.db.SetMaxIdleConns(0)
	for pragma, want := range map[string]int{"PRAGMA foreign_keys": 1, "PRAGMA busy_timeout": 5000} {
		var n int
		if err := s.db.QueryRow(pragma).Scan(&n); err != nil || n != want {
			t.Fatalf("%s = %d, want %d: %v", pragma, n, want, err)
		}
	}
	mustFail := func(what, query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err == nil {
			t.Fatalf("accepted %s", what)
		}
	}
	mustFail("second free pocket", "INSERT INTO savings_pockets(user_id,kind) VALUES(?,'FREE')", a.ID)
	mustFail("archived free pocket", "UPDATE savings_pockets SET archived_at=? WHERE user_id=?", ledgerNow, a.ID)
	mustFail("blank goal", "INSERT INTO savings_pockets(user_id,kind,name) VALUES(?,'GOAL',' ')", a.ID)
	goal, command, onlyB := uuid.New(), uuid.New(), uuid.New()
	if _, err := s.db.Exec("INSERT INTO savings_pockets(user_id,id,kind,name) VALUES(?,?,'GOAL','synthetic')", a.ID, goal); err != nil {
		t.Fatal(err)
	}
	const insertCommand = `INSERT INTO savings_commands(user_id,command_id,kind,canonical_request,created_at)
 VALUES(?,?,'ALLOCATE','{}',?)`
	for _, pair := range [][2]uuid.UUID{{a.ID, command}, {b.ID, command}, {b.ID, onlyB}} {
		if _, err := s.db.Exec(insertCommand, pair[0], pair[1], ledgerNow); err != nil {
			t.Fatal(err)
		}
	}
	mustFail("reused command", insertCommand, a.ID, command, ledgerNow)
	const transfer = `INSERT INTO savings_transfers(user_id,command_id,line_no,from_id,to_id,amount,effective_at,sequence)
 VALUES(?,?,?,?,?,?,?,?)`
	mustFail("foreign command", transfer, a.ID, onlyB, 0, freeA, goal, 1, ledgerNow, 1)
	mustFail("foreign source", transfer, a.ID, command, 0, freeB, goal, 1, ledgerNow, 1)
	mustFail("foreign destination", transfer, a.ID, command, 0, freeA, freeB, 1, ledgerNow, 1)
	mustFail("same endpoints", transfer, a.ID, command, 0, freeA, freeA, 1, ledgerNow, 1)
	for _, invalid := range []any{-1, 0, 0.5, domain.MaxMoney + 1, "text"} {
		mustFail("invalid amount", transfer, a.ID, command, 0, freeA, goal, invalid, ledgerNow, 1)
	}
	if _, err := s.db.Exec(transfer, a.ID, command, 0, freeA, goal, domain.MaxMoney, ledgerNow, 1); err != nil {
		t.Fatal(err)
	}
	mustFail("duplicate line", transfer, a.ID, command, 0, freeA, goal, 1, ledgerNow, 2)
	mustFail("duplicate sequence", transfer, a.ID, command, 1, freeA, goal, 1, ledgerNow, 1)
	if len(snapshot(t, s.db, "PRAGMA foreign_key_check")) != 0 {
		t.Fatal("foreign key integrity failure")
	}
}

func TestSavingsMigrationProfileInitializationIsAtomic(t *testing.T) {
	s, existing := ledgerStore(t)
	original := savingsFreeID(t, s, existing.ID)
	execSQL(t, s.db, `CREATE TRIGGER reject_initial_revision BEFORE INSERT ON financial_versions
 BEGIN SELECT RAISE(ABORT,'injected profile failure'); END`)
	if _, err := s.ProvisionUser(t.Context(), "new-profile"); err == nil {
		t.Fatal("expected profile initialization failure")
	}
	for _, table := range []string{"users", "settings", "savings_pockets", "financial_versions"} {
		if len(snapshot(t, s.db, "SELECT * FROM "+table)) != 1 {
			t.Fatalf("partial profile in %s", table)
		}
	}
	execSQL(t, s.db, "DROP TRIGGER reject_initial_revision")
	created := savingsProfile(t, s, "new-profile")
	if savingsFreeID(t, s, created.ID) == original || savingsFreeID(t, s, existing.ID) != original {
		t.Fatal("retry did not preserve separate free pockets")
	}
}
