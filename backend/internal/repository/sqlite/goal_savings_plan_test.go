package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/google/uuid"
)

func TestGoalSavingsPlanMigrationAndJournal(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "plan-upgrade.db")
	old := savingsVersionFour(t, path)
	old.now = operationNow
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for range items[4:10] {
		if _, err := applyNextMigration(ctx, old.db, items[:10]); err != nil {
			t.Fatal(err)
		}
	}
	user := savingsProfile(t, old, "plan-upgrade")
	owner := user.ID
	goal := storeSavingsGoal(t, old, owner, "June")
	other := storeSavingsGoal(t, old, owner, "July")
	if _, err = old.SetGoalTarget(ctx, owner, progress.Change{ID: uuid.New(), GoalID: goal, Target: new(int64(500))}, operationNow); err != nil {
		t.Fatal(err)
	}
	rows := func(s *Store) map[string][]string {
		t.Helper()
		image := sourceRows(t, s)
		for _, table := range []string{"goal_targets", "play_settings", "play_commands", "play_challenges"} {
			image[table] = snapshot(t, s.db, "SELECT * FROM "+table+" ORDER BY rowid")
		}
		return image
	}
	before := rows(old)
	version := storeSavingsState(t, old, owner, ledgerNow).Version
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *Store {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	first, err := s.GoalSavingsPlan(ctx, owner, goal, operationNow)
	if err != nil || first.Version != version || first.Sequence != 0 || first.Monthly != nil || first.Deadline != nil ||
		first.Created != domain.DateFromTime(ledgerNow) || first.TargetSequence != 1 || *first.Target != 500 || !reflect.DeepEqual(before, rows(s)) {
		t.Fatalf("migration changed goal: %+v, %v", first, err)
	}
	change := domain.GoalPlanChange{ID: uuid.New(), GoalID: goal, Monthly: new(int64(123)), Deadline: new("2027-01-01")}
	if seq, err := s.SetGoalSavingsPlan(ctx, owner, change, operationNow); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	execSQL(t, s.db, "CREATE TRIGGER abort_plan AFTER INSERT ON goal_savings_plans BEGIN SELECT RAISE(ABORT,'fail'); END")
	next := domain.GoalPlanChange{ID: uuid.New(), GoalID: goal, Expected: 1, Deadline: new("9999-12-31")}
	if seq, err := s.SetGoalSavingsPlan(ctx, owner, next, operationNow); err == nil || seq != 0 {
		t.Fatal("returned a receipt on failure")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	kept, err := s.GoalSavingsPlan(ctx, owner, goal, operationNow)
	if err != nil || kept.Sequence != 1 || *kept.Monthly != 123 || kept.Deadline.String() != "2027-01-01" {
		t.Fatalf("rollback: %+v %v", kept, err)
	}
	execSQL(t, s.db, "DROP TRIGGER abort_plan")
	if seq, err := s.SetGoalSavingsPlan(ctx, owner, next, operationNow); err != nil || seq != 2 {
		t.Fatal(seq, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	noClock := func() time.Time { t.Fatal("replay checked current time"); return time.Time{} }
	if seq, err := s.SetGoalSavingsPlan(ctx, owner, change, noClock); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	for _, mutate := range []func(*domain.GoalPlanChange){
		func(c *domain.GoalPlanChange) { c.GoalID = other }, func(c *domain.GoalPlanChange) { c.Expected++ },
		func(c *domain.GoalPlanChange) { c.Monthly = nil }, func(c *domain.GoalPlanChange) { c.Deadline = nil },
	} {
		reused := change
		mutate(&reused)
		_, err := s.SetGoalSavingsPlan(ctx, owner, reused, noClock)
		requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	}
	a, err := s.GoalSavingsPlan(ctx, owner, goal, operationNow)
	if err != nil || a.Sequence != 2 || a.Monthly != nil || a.Deadline.String() != "9999-12-31" {
		t.Fatalf("replay replaced current settings: %+v %v", a, err)
	}
	b, err := s.GoalSavingsPlan(ctx, owner, other, operationNow)
	if err != nil || b.Sequence != 0 || b.Deadline != nil || b.Monthly != nil || !reflect.DeepEqual(before, rows(s)) {
		t.Fatal("settings changed another goal or ledger", err)
	}
}

func TestGoalSavingsPlanConcurrentWrites(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "plan-writers.db")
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
	owner := savingsProfile(t, a, "writers").ID
	goal := storeSavingsGoal(t, a, owner, "Vacation")
	changes := [2]domain.GoalPlanChange{
		{ID: uuid.New(), GoalID: goal, Monthly: new(int64(200))},
		{ID: uuid.New(), GoalID: goal, Monthly: new(int64(300))},
	}
	type outcome struct {
		index int
		seq   int64
		err   error
	}
	done := make(chan outcome, 2)
	start := make(chan struct{})
	for i, s := range []*Store{a, b} {
		go func() {
			<-start
			seq, err := s.SetGoalSavingsPlan(ctx, owner, changes[i], operationNow)
			done <- outcome{i, seq, err}
		}()
	}
	close(start)
	win, lose := <-done, <-done
	if win.err != nil {
		win, lose = lose, win
	}
	if win.err != nil || win.seq != 1 || lose.seq != 0 {
		t.Fatalf("writers: %+v %+v", win, lose)
	}
	requireSavingsCode(t, lose.err, "STALE_VERSION")
	plan, err := b.GoalSavingsPlan(ctx, owner, goal, operationNow)
	if err != nil || plan.Sequence != 1 || *plan.Monthly != *changes[win.index].Monthly {
		t.Fatal("did not retain winning change", err)
	}
}
