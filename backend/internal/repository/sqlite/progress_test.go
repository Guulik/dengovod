package sqlite

import (
	"errors"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestGoalTargetJournal(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "targets.db")
	open := func() *Store {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	user, err := s.ProvisionUser(ctx, "progress")
	if err != nil {
		t.Fatal(err)
	}
	owner := user.ID
	goal := storeSavingsGoal(t, s, owner, "test")
	clock := func() time.Time { return ledgerNow }
	target := int64(500)
	initial := storeSavingsState(t, s, owner, ledgerNow)
	c := progress.Change{ID: uuid.New(), GoalID: goal, Target: &target}
	_, err = s.SetGoalTarget(ctx, uuid.New(), c, clock)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other owner: %v", err)
	}
	if seq, err := s.SetGoalTarget(ctx, owner, c, clock); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	state, targets, err := s.ProgressSnapshot(ctx, owner, clock)
	if err != nil || !reflect.DeepEqual(state, initial) || *targets[goal].Amount != 500 {
		t.Fatal("financial state changed", err)
	}
	wrong := c
	wrong.Target = nil
	_, err = s.SetGoalTarget(ctx, owner, wrong, clock)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	second := open()
	outcomes := make(chan error, 2)
	for _, db := range []*Store{s, second} {
		go func() {
			_, err := db.SetGoalTarget(ctx, owner, progress.Change{ID: uuid.New(), GoalID: goal, Expected: 1}, clock)
			outcomes <- err
		}()
	}
	var wins int
	for range 2 {
		if err := <-outcomes; err != nil {
			requireSavingsCode(t, err, "STALE_VERSION")
		} else {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("writers: %d", wins)
	}
	if seq, err := s.SetGoalTarget(ctx, owner, c, clock); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	state, targets, err = s.ProgressSnapshot(ctx, owner, clock)
	if err != nil || !reflect.DeepEqual(state, initial) || targets[goal].Sequence != 2 || targets[goal].Amount != nil {
		t.Fatal("stale replay changed target", err)
	}
	execSQL(t, s.db, `CREATE TRIGGER fail_change AFTER INSERT ON goal_targets BEGIN SELECT RAISE(ABORT,'test'); END`)
	retry := progress.Change{ID: uuid.New(), GoalID: goal, Expected: 2, Target: &target}
	if _, err = s.SetGoalTarget(ctx, owner, retry, clock); err == nil {
		t.Fatal("trigger ignored")
	}
	execSQL(t, s.db, "DROP TRIGGER fail_change")
	if seq, err := s.SetGoalTarget(ctx, owner, retry, clock); err != nil || seq != 3 {
		t.Fatal(seq, err)
	}
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindArchive, GoalID: goal})
	retry.ID = uuid.New()
	retry.Expected = 3
	_, err = s.SetGoalTarget(ctx, owner, retry, clock)
	requireSavingsCode(t, err, "GOAL_ARCHIVED")
}

func TestGoalTargetsMigration008(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "seven.db")
	s := savingsVersionFour(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err = applyNextMigration(ctx, s.db, items[:7]); err != nil {
			t.Fatal(err)
		}
	}
	owner := savingsProfile(t, s, "test").ID
	clock := func() time.Time { return ledgerNow }
	c := savings.Command{ID: uuid.New(), Kind: savings.KindCreate, Name: "Trip", ExpectedVersion: storeSavingsState(t, s, owner, ledgerNow).Version}
	receipt, err := s.ApplySavings(ctx, owner, c, clock)
	if err != nil {
		t.Fatal(err)
	}
	before := storeSavingsState(t, s, owner, ledgerNow)
	broken := append([]migration(nil), items[:8]...)
	broken[7].script += "; SELECT * FROM no_table;"
	if _, err = applyNextMigration(ctx, s.db, broken); err == nil {
		t.Fatal("failed migration committed")
	}
	var n int
	if err = s.db.QueryRow("SELECT (SELECT COUNT(*) FROM schema_migrations)+(SELECT COUNT(*) FROM sqlite_master WHERE name='goal_targets')").Scan(&n); err != nil || n != 7 {
		t.Fatal(n, err)
	}
	if _, err = applyNextMigration(ctx, s.db, items[:8]); err != nil {
		t.Fatal(err)
	}
	after, targets, err := s.ProgressSnapshot(ctx, owner, clock)
	if err != nil || len(targets) != 0 || !reflect.DeepEqual(before, after) {
		t.Fatal("ledger changed", err)
	}
	replay, err := s.ApplySavings(ctx, owner, c, clock)
	if err != nil || !reflect.DeepEqual(receipt, replay) {
		t.Fatal("receipt changed", err)
	}
}
