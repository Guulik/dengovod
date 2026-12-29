package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestGoalSavingsPlanRollbackAtMigrationReceipt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	old, u := rangeStoreBefore010(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyNextMigration(t.Context(), old.db, items[:10]); err != nil {
		t.Fatal(err)
	}
	goal := storeSavingsGoal(t, old, u.ID, "Holiday")
	storeSavingsCommand(t, old, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 123_456}}})
	expense := goalExpense(15_000, goal)
	expense.Plan.DateTo = new(expense.Plan.Date.AddDays(1))
	receipt := applyCmd(t, old, u, expense)
	rows := sourceRows(t, old)
	before := operationSnapshot(t, old, u)
	execSQL(t, old.db, `CREATE TRIGGER stop_011 AFTER INSERT ON schema_migrations
 WHEN NEW.version=11 BEGIN SELECT RAISE(FAIL,'failed 011 marker'); END`)
	const schema = "SELECT * FROM sqlite_schema ORDER BY name"
	const history = "SELECT * FROM schema_migrations ORDER BY version"
	tables, versions := snapshot(t, old.db, schema), snapshot(t, old.db, history)
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("opened a partially migrated database")
	} else if !strings.Contains(err.Error(), "failed 011 marker") {
		t.Fatalf("failed before recording 011: %v", err)
	}
	if !reflect.DeepEqual(tables, snapshot(t, old.db, schema)) || !reflect.DeepEqual(versions, snapshot(t, old.db, history)) ||
		!reflect.DeepEqual(rows, sourceRows(t, old)) {
		t.Fatal("failed migration left schema, history or ledger changes")
	}
	execSQL(t, old.db, "DROP TRIGGER stop_011")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s := openRangeStore(t, path)
	if len(snapshot(t, s.db, "SELECT * FROM goal_savings_plans")) != 0 {
		t.Fatal("migration created plan history without a command")
	}
	// Reusing an old operation UUID in this independent command journal must
	// leave the original operation receipt and the underlying ledger intact.
	save := domain.GoalPlanChange{ID: expense.CommandID, GoalID: goal, Monthly: new(int64(12_345))}
	if seq, err := s.SetGoalSavingsPlan(t.Context(), u.ID, save, operationNow); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	if applyCmd(t, s, u, expense) != receipt || !reflect.DeepEqual(before, operationSnapshot(t, s, u)) ||
		!reflect.DeepEqual(rows, sourceRows(t, s)) {
		t.Fatal("011 retry or plan settings changed the old ledger or operation receipt")
	}
}

func TestGoalSavingsPlanSchemaConstraints(t *testing.T) {
	s, u := ledgerStore(t)
	goal := storeSavingsGoal(t, s, u.ID, "Home")
	other := savingsProfile(t, s, "other")
	insert := func(owner, id uuid.UUID, seq, monthly, deadline any) error {
		_, err := s.db.ExecContext(t.Context(), `INSERT INTO goal_savings_plans
 (user_id,goal_id,sequence,command_id,monthly_kopecks,deadline,changed_at) VALUES(?,?,?,?,?,?,?)`,
			owner, goal, seq, id, monthly, deadline, ledgerNow)
		return err
	}
	id := uuid.New()
	if err := insert(u.ID, id, 1, domain.MaxMoney, "2028-02-29"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                   string
		owner, command         uuid.UUID
		seq, monthly, deadline any
	}{
		{"foreign goal", other.ID, uuid.New(), 1, 1, nil},
		{"duplicate sequence", u.ID, uuid.New(), 1, nil, nil},
		{"duplicate command", u.ID, id, 2, nil, nil},
		{"zero sequence", u.ID, uuid.New(), 0, nil, nil},
		{"fractional sequence", u.ID, uuid.New(), 1.5, nil, nil},
		{"zero amount", u.ID, uuid.New(), 2, 0, nil},
		{"fractional amount", u.ID, uuid.New(), 2, 1.5, nil},
		{"overflow", u.ID, uuid.New(), 2, domain.MaxMoney + 1, nil},
		{"invalid day", u.ID, uuid.New(), 2, nil, "2027-02-29"},
		{"invalid format", u.ID, uuid.New(), 2, nil, "2027-07-01T00:00:00"},
	} {
		if err := insert(tc.owner, tc.command, tc.seq, tc.monthly, tc.deadline); err == nil {
			t.Fatalf("011 accepted %s", tc.name)
		}
	}
	if err := insert(u.ID, uuid.New(), 2, nil, nil); err != nil {
		t.Fatalf("valid clearing rejected: %v", err)
	}
}

// A goal UUID is only unique within its owner. Force the collision allowed
// by the composite key and use the same command UUID in both profiles.
func TestGoalSavingsPlanConcurrentReplaysByOwner(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "profiles.db")
	s := openRangeStore(t, path)
	a, b := savingsProfile(t, s, "alice"), savingsProfile(t, s, "bob")
	ledgerAnchor(t, s, a, 1_000, ledgerNow)
	goal := storeSavingsGoal(t, s, a.ID, "Home")
	if _, err := s.db.ExecContext(ctx, `INSERT INTO savings_pockets(user_id,id,kind,name,created_at)
 VALUES(?,?,'GOAL','Home',?)`, b.ID, goal, ledgerNow); err != nil {
		t.Fatal(err)
	}
	storeSavingsCommand(t, s, a.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 400}}})
	target := progress.Change{ID: uuid.New(), GoalID: goal, Target: new(int64(900))}
	if _, err := s.SetGoalTarget(ctx, a.ID, target, operationNow); err != nil {
		t.Fatal(err)
	}
	exclusive := storeSavingsGoal(t, s, a.ID, "Private")
	initial := sourceRows(t, s)
	for _, id := range []uuid.UUID{exclusive, savingsFreeID(t, s, b.ID)} {
		if _, err := s.GoalSavingsPlan(ctx, b.ID, id, operationNow); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("lookup of a foreign or non-goal pocket: %v", err)
		}
		bad := domain.GoalPlanChange{ID: uuid.New(), GoalID: id, Monthly: new(int64(100))}
		if seq, err := s.SetGoalSavingsPlan(ctx, b.ID, bad, operationNow); !errors.Is(err, domain.ErrNotFound) || seq != 0 {
			t.Fatalf("could write to a foreign or non-goal pocket: %d, %v", seq, err)
		}
	}
	history := domain.GoalPlanChange{ID: uuid.New(), GoalID: goal, Monthly: new(int64(100))}
	if seq, err := s.SetGoalSavingsPlan(ctx, b.ID, history, operationNow); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	shared := uuid.New()
	save := domain.GoalPlanChange{ID: shared, GoalID: goal, Monthly: new(int64(300)), Deadline: new("2028-02-29")}
	clearB := domain.GoalPlanChange{ID: shared, GoalID: goal, Expected: 1}
	type request struct {
		owner  uuid.UUID
		change domain.GoalPlanChange
	}
	type result struct {
		request
		seq int64
		err error
	}
	start := make(chan struct{})
	done := make(chan result, 4)
	peers := []*Store{s, openRangeStore(t, path), openRangeStore(t, path), openRangeStore(t, path)}
	for i, pair := range []request{{a.ID, save}, {b.ID, clearB}, {a.ID, save}, {b.ID, clearB}} {
		go func() {
			<-start
			seq, err := peers[i].SetGoalSavingsPlan(ctx, pair.owner, pair.change, operationNow)
			done <- result{pair, seq, err}
		}()
	}
	close(start)
	for range peers {
		r := <-done
		if r.err != nil || r.seq != r.change.Expected+1 {
			t.Errorf("incorrect receipt for %s: %d, %v", r.owner, r.seq, r.err)
		}
	}
	for _, peer := range peers {
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s = openRangeStore(t, path)
	if seq, err := s.SetGoalSavingsPlan(ctx, b.ID, history, operationNow); seq != 1 || err != nil {
		t.Fatalf("lost B's receipt after clearing: %d, %v", seq, err)
	}
	// Both IDs exist under B as well, but A's request cannot replace B's clear.
	_, err := s.SetGoalSavingsPlan(ctx, b.ID, save, operationNow)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	first, err := s.GoalSavingsPlan(ctx, a.ID, goal, operationNow)
	if err != nil || first.Balance != 400 || first.TargetSequence != 1 || first.Target == nil || *first.Target != 900 ||
		first.Sequence != 1 || first.Monthly == nil || *first.Monthly != 300 || first.Deadline == nil || first.Deadline.String() != "2028-02-29" {
		t.Fatalf("incorrect A plan: %+v, %v", first, err)
	}
	second, err := s.GoalSavingsPlan(ctx, b.ID, goal, operationNow)
	if err != nil || second.Balance != 0 || second.TargetSequence != 0 || second.Target != nil ||
		second.Sequence != 2 || second.Monthly != nil || second.Deadline != nil {
		t.Fatalf("incorrect B plan: %+v, %v", second, err)
	}
	if len(snapshot(t, s.db, "SELECT * FROM goal_savings_plans")) != 3 || !reflect.DeepEqual(initial, sourceRows(t, s)) {
		t.Fatal("unexpected history or changes to financial data")
	}
}

func TestGoalSavingsPlanReadPinsSettingsTargetAndBalance(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "snapshot.db")
	reader := openRangeStore(t, path)
	execSQL(t, reader.db, "PRAGMA journal_mode=WAL")
	writer := openRangeStore(t, path)
	u := savingsProfile(t, writer, "owner")
	ledgerAnchor(t, writer, u, 100_000, ledgerNow)
	goal := storeSavingsGoal(t, writer, u.ID, "Vacation")
	version := storeSavingsState(t, reader, u.ID, ledgerNow).Version
	// Commit three real commands after the first read but before the
	// balance and target are read. Only a subsequent GET should see them.
	old, err := reader.GoalSavingsPlan(ctx, u.ID, goal, func() time.Time {
		plan := domain.GoalPlanChange{ID: uuid.New(), GoalID: goal, Monthly: new(int64(1_000))}
		if _, err := writer.SetGoalSavingsPlan(ctx, u.ID, plan, operationNow); err != nil {
			t.Fatal(err)
		}
		target := progress.Change{ID: uuid.New(), GoalID: goal, Target: new(int64(80_000))}
		if _, err := writer.SetGoalTarget(ctx, u.ID, target, operationNow); err != nil {
			t.Fatal(err)
		}
		storeSavingsCommand(t, writer, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 20_000}}})
		return ledgerNow
	})
	if err != nil || old.Version != version || old.Balance != 0 || old.Sequence != 0 || old.Monthly != nil || old.TargetSequence != 0 || old.Target != nil {
		t.Fatalf("mixed snapshots: %+v, %v", old, err)
	}
	current, err := reader.GoalSavingsPlan(ctx, u.ID, goal, operationNow)
	if err != nil || current.Version == version || current.Balance != 20_000 || current.Sequence != 1 || current.Monthly == nil ||
		*current.Monthly != 1_000 || current.TargetSequence != 1 || current.Target == nil || *current.Target != 80_000 {
		t.Fatalf("new snapshot did not include all changes: %+v, %v", current, err)
	}
}
