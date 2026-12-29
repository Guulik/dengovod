package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestPlanningSnapshotConsistentDuringChange(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "planning.db")
	read, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	execSQL(t, read.db, "PRAGMA journal_mode=WAL")
	write, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	u := savingsProfile(t, read, "read")
	other := savingsProfile(t, read, "other")
	id := storeSavingsGoal(t, read, u.ID, "Same")
	storeSavingsGoal(t, read, other.ID, "Same")
	change := domain.GoalPlanChange{ID: uuid.New(), GoalID: id, Monthly: new(int64(400)), Deadline: new("2027-01-01")}
	if _, err := write.SetGoalSavingsPlan(ctx, u.ID, change, operationNow); err != nil {
		t.Fatal(err)
	}
	initial := operationSnapshot(t, read, u)
	calls := 0
	inFlight, err := read.PlanningSnapshot(ctx, u.ID, func() time.Time {
		calls++
		change.ID, change.Expected, change.Monthly = uuid.New(), 1, nil
		if _, err := write.SetGoalSavingsPlan(ctx, u.ID, change, operationNow); err != nil {
			t.Fatal(err)
		}
		if _, err := write.SetGoalTarget(ctx, u.ID, progress.Change{ID: uuid.New(), GoalID: id, Target: new(int64(200))}, operationNow); err != nil {
			t.Fatal(err)
		}
		storeSavingsCommand(t, write, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 500})
		return ledgerNow
	})
	if err != nil || calls != 1 || len(inFlight.Goals) != 1 || inFlight.Goals[0].ID != id || inFlight.Goals[0].Target != nil || *inFlight.Goals[0].Monthly != 400 || !reflect.DeepEqual(initial, inFlight.Ledger) {
		t.Fatalf("mixed snapshots or profiles: %v", err)
	}
	next, err := read.PlanningSnapshot(ctx, u.ID, operationNow)
	if err != nil || next.Goals[0].Monthly != nil || *next.Goals[0].Target != 200 || next.Goals[0].Deadline.String() != "2027-01-01" || len(next.Ledger.Anchors) != 1 {
		t.Fatal("missing latest changes", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := read.PlanningSnapshot(cancelled, u.ID, operationNow); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
