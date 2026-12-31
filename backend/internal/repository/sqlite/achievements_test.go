package sqlite

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/achievements"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func badgeThreshold(t *testing.T, s *Store, owner, goal uuid.UUID, sequence int64, amount *int64) {
	t.Helper()
	change := progress.Change{ID: uuid.New(), GoalID: goal, Expected: sequence, Target: amount}
	if seq, err := s.SetGoalTarget(t.Context(), owner, change, operationNow); err != nil || seq != sequence+1 {
		t.Fatalf("set target: %v, %v", seq, err)
	}
}

func badgeRead(t *testing.T, s *Store, owner uuid.UUID) ([]achievements.Badge, error) {
	t.Helper()
	tx, err := s.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	badges, err := earnedBadges(t.Context(), tx, owner)
	if err != nil {
		return badges, err
	}
	return badges, tx.Commit()
}

func checkBadges(t *testing.T, s *Store, owner uuid.UUID, expected ...achievements.Badge) {
	t.Helper()
	got, err := badgeRead(t, s, owner)
	if err != nil || got == nil || !slices.Equal(got, expected) {
		t.Fatalf("badges %v, want %v, error %v", got, expected, err)
	}
}

func badgeAllocation(t *testing.T, s *Store, owner, id uuid.UUID, at time.Time, lines ...savings.Line) savings.Command {
	t.Helper()
	state := storeSavingsState(t, s, owner, at)
	c := savings.Command{ID: id, ExpectedVersion: state.Version, Kind: savings.KindAllocate, Lines: lines}
	if _, err := s.ApplySavings(t.Context(), owner, c, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEarnedBadgesUsePriorTargetAndImmutableReceipt(t *testing.T) {
	s, user := ledgerStore(t)
	owner := user.ID
	goal := storeSavingsGoal(t, s, owner, "A")
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindReconcile, Amount: 1000})
	deposit := func(amount int64) {
		badgeAllocation(t, s, owner, uuid.New(), ledgerNow, savings.Line{GoalID: goal, Amount: amount})
	}
	// All writes have the same timestamp. The last target at a revision
	// belongs to the NEXT allocation, even when the last edit clears it.
	deposit(25)
	badgeThreshold(t, s, owner, goal, 0, new(int64(100)))
	badgeThreshold(t, s, owner, goal, 1, new(int64(200)))
	checkBadges(t, s, owner)
	deposit(25)
	badgeThreshold(t, s, owner, goal, 2, nil)
	deposit(50)
	badgeThreshold(t, s, owner, goal, 3, new(int64(100)))
	deposit(1)
	expected := achievements.Badge{GoalID: goal, Kind: "quarter", EarnedAt: ledgerNow.In(domain.Moscow)}
	checkBadges(t, s, owner, expected)

	// A late purchase changes today's reconstructed balance. Undoing it
	// crosses 100%, but neither the actual purchase nor correction is a deposit.
	purchase := newOperation(domain.EventKindExpense, 60)
	purchase.FundingAware = true
	purchase.Plan.GoalID = goal
	purchase.Plan.Date = domain.DateFromTime(ledgerNow).AddDays(-1)
	purchase.Fact = &domain.OperationFact{GoalID: goal, EffectiveAt: ledgerNow.Add(-24 * time.Hour)}
	key, err := domain.ParseOperationKey(applyCmd(t, s, user, purchase).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	checkBadges(t, s, owner, expected)
	undo := operationCmd(t, s, user, key, "unconfirm")
	undo.FundingAware = true
	applyCmd(t, s, user, undo)
	deposit(1)
	other := storeSavingsGoal(t, s, owner, "B")
	badgeThreshold(t, s, owner, other, 0, new(int64(100)))
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindMove, FromGoalID: goal, ToGoalID: other, Amount: 100})
	checkBadges(t, s, owner, expected)
}

func TestEarnedBadgesBatchOrderReplayAndArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "achievements.db")
	open := func() *Store {
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	s := open()
	user := savingsProfile(t, s, "owner")
	owner := user.ID
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindReconcile, Amount: 1000})
	var lines []savings.Line
	for _, name := range []string{"A", "B", "C", "D", "E"} {
		id := storeSavingsGoal(t, s, owner, name)
		badgeThreshold(t, s, owner, id, 0, new(int64(100)))
		lines = append(lines, savings.Line{GoalID: id, Amount: 100})
	}
	lines[4], lines[3] = lines[3], lines[4]
	at := time.Date(2026, 7, 11, 21, 0, 0, 123456789, time.UTC)
	badgeAllocation(t, s, owner, uuid.New(), ledgerNow, lines[:3]...)
	batch := badgeAllocation(t, s, owner, uuid.New(), at, lines[3:]...)
	var expected []achievements.Badge
	for i, line := range lines {
		when := ledgerNow
		if i >= 3 {
			when = at
		}
		kinds := []string{"quarter", "half", "complete"}
		if i == 0 {
			kinds = append(kinds, "first")
		}
		if i == 4 {
			kinds = append(kinds, "five")
		}
		for _, kind := range kinds {
			expected = append(expected, achievements.Badge{GoalID: line.GoalID, Kind: kind, EarnedAt: when.In(domain.Moscow)})
		}
	}
	checkBadges(t, s, owner, expected...)
	goal := lines[0].GoalID
	for _, cmd := range []savings.Command{
		{Kind: savings.KindReturn, GoalID: goal, Amount: 100},
		{Kind: savings.KindRename, GoalID: goal, Name: "new"},
		{Kind: savings.KindArchive, GoalID: goal},
		{Kind: savings.KindRestore, GoalID: goal},
	} {
		cmd.ID = uuid.New()
		cmd.ExpectedVersion = storeSavingsState(t, s, owner, at).Version
		if _, err := s.ApplySavings(t.Context(), owner, cmd, func() time.Time { return at }); err != nil {
			t.Fatal(err)
		}
		checkBadges(t, s, owner, expected...)
	}
	badgeThreshold(t, s, owner, goal, 1, new(int64(50)))
	badgeAllocation(t, s, owner, uuid.New(), at, savings.Line{GoalID: goal, Amount: 50})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	before := operationRows(t, s)
	targets := snapshot(t, s.db, "SELECT * FROM goal_targets ORDER BY rowid")
	if _, err := s.ApplySavings(t.Context(), owner, batch, operationNow); err != nil {
		t.Fatal(err)
	}
	checkBadges(t, s, owner, expected...)
	checkBadges(t, s, owner, expected...)
	if !reflect.DeepEqual(before, operationRows(t, s)) || !reflect.DeepEqual(targets, snapshot(t, s.db, "SELECT * FROM goal_targets ORDER BY rowid")) {
		t.Fatal("reading badges or replay changed history")
	}
}

func TestEarnedBadgesScopeAndCorruptHistory(t *testing.T) {
	s, user := ledgerStore(t)
	other := savingsProfile(t, s, "second")
	goal := storeSavingsGoal(t, s, user.ID, "A")
	// A valid composite key allows the same local goal and request IDs
	// in another profile. Its threshold must never affect this owner.
	if _, err := s.db.ExecContext(t.Context(), "INSERT INTO savings_pockets(user_id,id,kind,name) VALUES(?,?,'GOAL','A')", other.ID, goal); err != nil {
		t.Fatal(err)
	}
	shared := uuid.New()
	for _, owner := range []uuid.UUID{user.ID, other.ID} {
		storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindReconcile, Amount: 1000})
		target := int64(100)
		if owner == other.ID {
			target = 200
		}
		badgeThreshold(t, s, owner, goal, 0, &target)
		badgeAllocation(t, s, owner, shared, ledgerNow, savings.Line{GoalID: goal, Amount: 25})
	}
	quarter := achievements.Badge{GoalID: goal, Kind: "quarter", EarnedAt: ledgerNow.In(domain.Moscow)}
	checkBadges(t, s, user.ID, quarter)
	checkBadges(t, s, other.ID)
	next := badgeAllocation(t, s, user.ID, uuid.New(), ledgerNow, savings.Line{GoalID: goal, Amount: 25})
	if _, err := s.db.ExecContext(t.Context(), `UPDATE savings_commands SET receipt_json=json_replace(receipt_json,'$.State.Free',0)
 WHERE user_id=? AND command_id=?`, user.ID, next.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := badgeRead(t, s, user.ID); err == nil || got != nil {
		t.Fatalf("corrupt history yielded partial awards: %v, %v", got, err)
	}
	checkBadges(t, s, other.ID)
	badgeThreshold(t, s, other.ID, goal, 1, new(int64(25)))
	if _, err := s.db.ExecContext(t.Context(), "DELETE FROM goal_targets WHERE user_id=? AND sequence=1", other.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := badgeRead(t, s, other.ID); err == nil || got != nil {
		t.Fatalf("gap in target history yielded awards: %v, %v", got, err)
	}
}
