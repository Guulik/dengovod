package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/play"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

func TestPlayMigration009AndConcurrentStart(t *testing.T) {
	ctx := t.Context()
	clock := func() time.Time { return ledgerNow }
	path := filepath.Join(t.TempDir(), "eight.db")
	s := savingsVersionFour(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err = applyNextMigration(ctx, s.db, items[:8]); err != nil {
			t.Fatal(err)
		}
	}
	owner := savingsProfile(t, s, "test").ID
	goal := storeSavingsGoal(t, s, owner, "Reserve")
	if _, err = s.SetGoalTarget(ctx, owner, progress.Change{ID: uuid.New(), GoalID: goal, Target: new(int64(1000))}, clock); err != nil {
		t.Fatal(err)
	}
	before, targets, err := s.ProgressSnapshot(ctx, owner, clock)
	if err != nil {
		t.Fatal(err)
	}
	broken := append([]migration(nil), items[:9]...)
	broken[8].script += ";SELECT * FROM missing_table;"
	if _, err = applyNextMigration(ctx, s.db, broken); err == nil {
		t.Fatal("migration failure ignored")
	}
	var n int
	if err = s.db.QueryRow("SELECT (SELECT COUNT(*) FROM schema_migrations)+(SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'play_%')").Scan(&n); err != nil || n != 8 {
		t.Fatal("migration did not roll back", err)
	}
	if _, err = applyNextMigration(ctx, s.db, items[:9]); err != nil {
		t.Fatal(err)
	}
	// Use production connections for both writers, including busy_timeout.
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	flags := rules.Flags{Challenges: true}
	initial, err := s.PlayState(ctx, owner, rules.Flags{}, clock)
	if err != nil || initial.Enabled || len(initial.Challenges) > 0 || initial.FinancialVersion != before.Version {
		t.Fatal("unexpected defaults", err)
	}
	enable := play.Command{ID: uuid.New(), Action: "enable", ExpectedVersion: initial.Version}
	if _, err = s.ApplyPlay(ctx, owner, enable, rules.Flags{}, clock); err == nil {
		t.Fatal("enabled without any flags")
	}
	version, err := s.ApplyPlay(ctx, owner, enable, flags, clock)
	if err != nil {
		t.Fatal(err)
	}
	start := play.Command{ID: uuid.New(), Action: "save", ExpectedVersion: version, FinancialVersion: before.Version,
		GoalID: goal, Deadline: "2026-07-11", TargetSequence: 1}
	execSQL(t, s.db, `CREATE TRIGGER stop_play BEFORE INSERT ON play_commands BEGIN SELECT RAISE(ABORT,'test'); END`)
	if _, err = s.ApplyPlay(ctx, owner, start, flags, clock); err == nil {
		t.Fatal("injected error ignored")
	}
	execSQL(t, s.db, "DROP TRIGGER stop_play")
	state, err := s.PlayState(ctx, owner, flags, clock)
	if err != nil || state.Version != version || len(state.Challenges) != 0 {
		t.Fatal("partial challenge or version", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	done := make(chan error, 2)
	for i, store := range []*Store{s, db} {
		cmd := start
		if i == 1 {
			cmd.ID = uuid.New()
		}
		go func() { _, err := store.ApplyPlay(ctx, owner, cmd, flags, clock); done <- err }()
	}
	var successes int
	for range 2 {
		if e := <-done; e == nil {
			successes++
		} else {
			requireSavingsCode(t, e, "STALE_VERSION")
		}
	}
	if successes != 1 {
		t.Fatal("expected one winner")
	}
	state, err = s.PlayState(ctx, owner, flags, clock)
	if err != nil || len(state.Challenges) != 1 {
		t.Fatal("no unique active challenge", err)
	}
	stop := play.Command{ID: uuid.New(), Action: "stop_save", ExpectedVersion: state.Version}
	stopped, err := s.ApplyPlay(ctx, owner, stop, rules.Flags{}, clock)
	if err != nil {
		t.Fatal(err)
	}
	start.ID, start.ExpectedVersion = uuid.New(), stopped
	active, err := s.ApplyPlay(ctx, owner, start, flags, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	replay, err := s.ApplyPlay(ctx, owner, stop, rules.Flags{}, func() time.Time { panic("clock read on replay") })
	if err != nil || replay != stopped {
		t.Fatal("lost receipt after reopen", err)
	}
	stop.Action = "disable"
	_, err = s.ApplyPlay(ctx, owner, stop, flags, clock)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	state, err = s.PlayState(ctx, owner, flags, clock)
	if err != nil || state.Version != active || len(state.Challenges) != 1 {
		t.Fatal("old stop cancelled the next challenge", err)
	}
	if err = s.db.QueryRow("SELECT COUNT(*) FROM play_challenges WHERE user_id=? AND stopped_at IS NOT NULL", owner).Scan(&n); err != nil || n != 1 {
		t.Fatal("missing stop history", err)
	}
	after, updated, err := s.ProgressSnapshot(ctx, owner, clock)
	if err != nil || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(targets, updated) {
		t.Fatal("play changed financial state", err)
	}
}

func TestPlayGoalGuardAndBrokenBadgeHistory(t *testing.T) {
	ctx := t.Context()
	s, u := ledgerStore(t)
	clock := func() time.Time { return ledgerNow }
	flags := rules.Flags{Achievements: true, Boss: true, Challenges: true}
	goala := storeSavingsGoal(t, s, u.ID, "negative")
	goalb := storeSavingsGoal(t, s, u.ID, "other")
	other := savingsProfile(t, s, "other").ID
	foreign := storeSavingsGoal(t, s, other, "negative")
	version, err := s.ApplyPlay(ctx, u.ID, play.Command{ID: uuid.New(), Action: "enable", ExpectedVersion: "0"}, flags, clock)
	if err != nil {
		t.Fatal(err)
	}
	run := func(goal uuid.UUID) error {
		_, err := s.ApplyPlay(ctx, u.ID, play.Command{Action: "runway", ID: uuid.New(), GoalID: goal, ExtraDays: 1, ExpectedVersion: version,
			FinancialVersion: storeSavingsState(t, s, u.ID, ledgerNow).Version}, flags, clock)
		return err
	}
	if err = run(foreign); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("foreign goal accepted", err)
	}
	requireSavingsCode(t, run(goala), "RUNWAY_UNAVAILABLE") // all 366 days covered
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindMove, FromGoalID: goala, ToGoalID: goalb, Amount: 1})
	requireSavingsCode(t, run(goala), "RUNWAY_UNAVAILABLE")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goala, Amount: 1}}})
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindArchive, GoalID: goala})
	requireSavingsCode(t, run(goala), "GOAL_ARCHIVED")
	// Damage only target history. A broken transfer receipt would also
	// invalidate the authoritative financial snapshot.
	if _, err = s.SetGoalTarget(ctx, u.ID, progress.Change{ID: uuid.New(), GoalID: goalb, Target: new(int64(100))}, clock); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s.db, "UPDATE goal_targets SET sequence=2")
	state, err := s.PlayState(ctx, u.ID, flags, clock)
	if err != nil || !state.BadgeError || len(state.Badges) > 0 {
		t.Fatal("badge error not isolated", err)
	}
	state, err = s.PlayState(ctx, u.ID, rules.Flags{}, clock)
	if err != nil || state.BadgeError {
		t.Fatal("read hidden badge history", err)
	}
}

func TestPlayFallbackDoesNotHideCancellationOrSettingsFailure(t *testing.T) {
	s, user := ledgerStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	flags := rules.Flags{Challenges: true}
	if _, err := s.PlayState(ctx, user.ID, flags, func() time.Time {
		cancel() // Settings read successfully, financial projection cancelled.
		return ledgerNow
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	execSQL(t, s.db, "DROP TABLE play_settings")
	if _, err := s.PlayState(t.Context(), user.ID, flags, func() time.Time { return ledgerNow }); err == nil {
		t.Fatal("broken personal settings interpreted as a finance failure")
	}
}
