package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestOperationMigrationRollbackAndDetachedFacts(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "prior.db")
	s := savingsVersionFour(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = applyNextMigration(ctx, s.db, items[:5]); err != nil {
		t.Fatal(err)
	}
	u := savingsProfile(t, s, "prior")
	ledgerAnchor(t, s, u, 1000, ledgerNow)
	var keys []domain.OperationKey
	for _, deleted := range []bool{true, false} {
		e := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
		postBalanceEvent(t, s, e, ledgerNow)
		keys = append(keys, domain.OperationKey{EventID: e.ID, OriginalDate: e.Recurrence.StartDate})
		if deleted {
			err = s.DeleteEvent(ctx, u.ID, e.ID)
		} else {
			e.Recurrence.StartDate = e.Recurrence.StartDate.AddDays(1)
			err = s.UpdateEvent(ctx, e)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		id := uuid.New()
		execSQL(t, s.db, "UPDATE ledger_clock SET value=value+1 WHERE id=1")
		if _, err = s.db.Exec(`INSERT INTO legacy_facts SELECT ?,?,?,value,'EXPENSE',100,NULL,'old' FROM ledger_clock WHERE id=1`, id, u.ID, ledgerNow); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, domain.OperationKey{EventID: id, Legacy: true})
	}
	before := operationSnapshot(t, s, u)
	if before.Revision == 0 || ledgerBalance(t, s, u) != 600 {
		t.Fatal("incomplete 005 fixture")
	}
	execSQL(t, s.db, `CREATE TRIGGER fail_006 BEFORE INSERT ON schema_migrations WHEN NEW.version=6 BEGIN SELECT RAISE(ABORT,'stop'); END`)
	if _, err = applyNextMigration(ctx, s.db, items); err == nil {
		t.Fatal("failure ignored")
	}
	if len(snapshot(t, s.db, "SELECT name FROM sqlite_schema WHERE name LIKE 'operation_%'")) != 0 || !reflect.DeepEqual(before, operationSnapshot(t, s, u)) {
		t.Fatal("partial 006 migration")
	}
	execSQL(t, s.db, "DROP TRIGGER fail_006")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, operationSnapshot(t, s, u)) || len(snapshot(t, s.db, "SELECT * FROM operation_exceptions")) != 0 {
			t.Fatal("006 changed historical data on open")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, key := range keys {
		action := []string{"unconfirm", "delete"}[i%2]
		cmd := operationCmd(t, s, u, key, action)
		r := applyCmd(t, s, u, cmd)
		if r.PlanRestored || applyCmd(t, s, u, cmd) != r || ledgerBalance(t, s, u) != 700+int64(i)*100 {
			t.Fatalf("lost or restored detached fact %v", key)
		}
		if _, ok := operationSnapshot(t, s, u).OperationPlan(key); ok {
			t.Fatal("invented plan")
		}
		rejectCmd(t, s, u, operationCmd(t, s, u, key, "cancel"), domain.ErrNotFound)
	}
	sibling := keys[1]
	sibling.OriginalDate = sibling.OriginalDate.AddDays(1)
	if _, ok := operationSnapshot(t, s, u).OperationPlan(sibling); !ok {
		t.Fatal("lost changed plan")
	}
}

func TestOperationExceptionIntegrity(t *testing.T) {
	s, u := ledgerStore(t)
	other := savingsProfile(t, s, "separate")
	a := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
	b := ledgerEvent(t, s, u, domain.EventKindExpense, 101)
	c := ledgerEvent(t, s, u, domain.EventKindExpense, 102)
	foreign := ledgerEvent(t, s, other, domain.EventKindExpense, 103)
	link := func(from, to uuid.UUID) error {
		_, err := s.db.Exec("INSERT INTO operation_exceptions VALUES(?,?,?,?)", u.ID, from, "2026-07-11", to)
		return err
	}
	if err := link(a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	before := operationSnapshot(t, s, u)
	for _, ids := range [][2]uuid.UUID{{c.ID, b.ID}, {b.ID, c.ID}, {c.ID, a.ID}, {c.ID, c.ID}, {foreign.ID, c.ID}, {c.ID, foreign.ID}} {
		if err := link(ids[0], ids[1]); err == nil {
			t.Fatalf("accepted invalid link %v", ids)
		}
	}
	if _, err := s.db.Exec("UPDATE operation_exceptions SET replacement_id=?", c.ID); err == nil {
		t.Fatal("replacement reassigned")
	}
	if !reflect.DeepEqual(before, operationSnapshot(t, s, u)) {
		t.Fatal("changed snapshot after rejection")
	}
	if _, err := s.db.Exec("UPDATE operation_exceptions SET replacement_id=NULL"); err != nil {
		t.Fatal(err)
	}
	if operationSnapshot(t, s, u).Revision <= before.Revision {
		t.Fatal("exception failed to advance revision")
	}
}

func TestOperationConcurrentReplayAndStaleVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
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
	u := savingsProfile(t, a, "concurrent")
	ledgerAnchor(t, a, u, 1000, ledgerNow)
	type outcome struct {
		r   domain.OperationReceipt
		err error
	}
	run := func(first, second domain.OperationCommand) (outcome, outcome) {
		ch := make(chan outcome, 2)
		for s, cmd := range map[*Store]domain.OperationCommand{a: first, b: second} {
			go func() {
				r, err := s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
				ch <- outcome{r, err}
			}()
		}
		return <-ch, <-ch
	}
	create := newOperation(domain.EventKindExpense, 100)
	create.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	left, right := run(create, create)
	if left.err != nil || right.err != nil || left.r != right.r || ledgerBalance(t, a, u) != 900 {
		t.Fatalf("concurrent create: %v %v", left, right)
	}
	key, err := domain.ParseOperationKey(left.r.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	undo := operationCmd(t, a, u, key, "unconfirm")
	left, right = run(undo, operationCmd(t, b, u, key, "unconfirm"))
	if left.err != nil {
		left, right = right, left
	}
	if left.err != nil || !errors.Is(right.err, domain.ErrConflict) || ledgerBalance(t, b, u) != 1000 {
		t.Fatalf("concurrent undo: %v %v", left, right)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if r := applyCmd(t, reopened, u, create); r.OperationID != key.String() || ledgerBalance(t, reopened, u) != 1000 {
		t.Fatal("lost durable replay")
	}
}

func TestOperationMigrationPreservesSavingsAndRecurringHistory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "source.db")
	s := savingsVersionFour(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = applyNextMigration(ctx, s.db, items[:5]); err != nil {
		t.Fatal(err)
	}
	u := savingsProfile(t, s, "with-goals")
	s.now = operationNow
	ledgerAnchor(t, s, u, 10000, ledgerNow.AddDate(0, 0, -1))
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
	interval := 1
	e.Recurrence = domain.RecurrenceRule{Type: domain.RecurrenceEveryNDays, IntervalDays: &interval, StartDate: domain.DateFromTime(ledgerNow).AddDays(-1)}
	if err = s.UpdateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeOccurrence(ctx, u.ID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: ledgerNow, EffectiveAt: &ledgerNow}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeOccurrence(ctx, u.ID, e.ID, e.Recurrence.StartDate.AddDays(3), domain.OccurrenceChange{Status: domain.OccurrenceCancelled, Now: ledgerNow}); err != nil {
		t.Fatal(err)
	}
	rule := legacyOneKopeckOverride(u.ID)
	rule.DateFrom = e.Recurrence.StartDate
	if err = s.CreateOverride(ctx, rule); err != nil {
		t.Fatal(err)
	}
	goal := storeSavingsGoal(t, s, u.ID, "reserve")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 500}}})
	before := operationSnapshot(t, s, u)
	journal := legacySavingsRows(t, s)
	checkEstimate(t, s, u, ledgerNow, 9399)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restore.db")
	if err = os.WriteFile(restored, image, 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path, restored} {
		s, err = Open(file)
		if err != nil {
			t.Fatal(err)
		}
		snap := operationSnapshot(t, s, u)
		checkEstimate(t, s, u, ledgerNow, 9399)
		if !reflect.DeepEqual(before, snap) || !reflect.DeepEqual(journal, legacySavingsRows(t, s)) {
			t.Fatal("006 changed the 005 journal")
		}
		key := domain.OperationKey{EventID: e.ID, OriginalDate: ledgerDate("2031-07-10")}
		if _, ok := snap.OperationPlan(key); !ok {
			t.Fatal("lost future occurrence")
		}
		if len(snapshot(t, s.db, "SELECT * FROM operation_exceptions")) != 0 {
			t.Fatal("migration expanded rule")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOperationMigrationRejectsBrokenReferences(t *testing.T) {
	for _, tc := range []struct{ name, problem string }{
		{"other owner", "occurrence owner mismatch"},
		{"missing event", "foreign key violation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := savingsVersionFour(t, filepath.Join(t.TempDir(), "broken.db"))
			items, err := loadMigrations(migrations)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = applyNextMigration(ctx, s.db, items[:5]); err != nil {
				t.Fatal(err)
			}
			u := savingsProfile(t, s, "original")
			other := savingsProfile(t, s, "other")
			e := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
			postBalanceEvent(t, s, e, ledgerNow)
			if tc.name == "other owner" {
				if _, err = s.db.Exec("UPDATE occurrence_states SET user_id=?", other.ID); err != nil {
					t.Fatal(err)
				}
				if len(snapshot(t, s.db, "PRAGMA foreign_key_check")) != 0 {
					t.Fatal("expected a valid pair of separate foreign keys")
				}
			} else {
				execSQL(t, s.db, "PRAGMA foreign_keys=OFF; DELETE FROM financial_events; PRAGMA foreign_keys=ON")
			}
			before := legacySavingsRows(t, s)
			history := snapshot(t, s.db, "SELECT * FROM schema_migrations ORDER BY version")
			schema := snapshot(t, s.db, "SELECT * FROM sqlite_schema ORDER BY name")
			for range 2 {
				err = applyMigrations(ctx, s.db, migrations)
				if err == nil || !strings.Contains(err.Error(), tc.problem) {
					t.Fatalf("expected %s, got %v", tc.problem, err)
				}
				if !reflect.DeepEqual(before, legacySavingsRows(t, s)) || !reflect.DeepEqual(history, snapshot(t, s.db, "SELECT * FROM schema_migrations ORDER BY version")) || !reflect.DeepEqual(schema, snapshot(t, s.db, "SELECT * FROM sqlite_schema ORDER BY name")) {
					t.Fatal("006 changed the failed 005 database")
				}
			}
		})
	}
}

func TestOperationMigrationRepairMarkedOverflow(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "marked.db")
	s := savingsVersionFour(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = applyNextMigration(ctx, s.db, items[:5]); err != nil {
		t.Fatal(err)
	}
	u := savingsProfile(t, s, "marked")
	yesterday := ledgerNow.AddDate(0, 0, -1)
	s.now = func() time.Time { return yesterday }
	ledgerAnchor(t, s, u, domain.MaxMoney, yesterday)
	const half = (domain.MaxMoney + 1) / 2
	var keys []domain.OperationKey
	marked := true
	for range 3 {
		e := balanceEvent(t, s, u, yesterday, domain.EventKindExpense, half)
		if _, err = s.ChangeOccurrence(ctx, u.ID, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{
			Status: domain.OccurrenceConfirmed, CountsTowardDayBudget: &marked, Now: yesterday,
		}); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, domain.OperationKey{EventID: e.ID, OriginalDate: e.Recurrence.StartDate})
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := ledgerBalance(t, s, u); got != domain.MaxMoney-3*half {
		t.Fatalf("migrated balance: %d", got)
	}
	// An already overflowing column must not conceal a real posting underflow.
	extra := newOperation(domain.EventKindExpense, half)
	extra.Plan.Date = keys[0].OriginalDate
	extra.Fact = &domain.OperationFact{EffectiveAt: yesterday, CountsTowardDayBudget: true}
	rejectOperationOverflow(t, s, u, extra)
	remove := operationCmd(t, s, u, keys[0], "delete")
	receipt := applyCmd(t, s, u, remove)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if applyCmd(t, s, u, remove) != receipt || ledgerBalance(t, s, u) != -1 {
		t.Fatal("first correction lost on restart")
	}
	// Two half payments still exceed the displayed day's limit by one.
	input := forecast.FromSnapshot(operationSnapshot(t, s, u), ledgerNow)
	input.RangeFrom, input.RangeTo = keys[0].OriginalDate, keys[0].OriginalDate
	_, err = forecast.CalculateContext(ctx, input)
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	applyCmd(t, s, u, operationCmd(t, s, u, keys[1], "delete"))
	checkEstimate(t, s, u, ledgerNow, domain.MaxMoney-half)
	// A new marked overflow is forbidden even across separate expense columns.
	extra.Plan.Necessity = domain.NecessityOptional
	rejectOperationOverflow(t, s, u, extra)
}
