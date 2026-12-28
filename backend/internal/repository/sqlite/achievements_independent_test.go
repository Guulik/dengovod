package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Keep fixture writes outside the timed loop. Use the real receipts, including
// their original balances, instead of duplicating a row or bypassing validation.
func BenchmarkIndependentAchievements(b *testing.B) {
	const deposits = 1000
	s, err := Open(filepath.Join(b.TempDir(), "badges.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ctx := b.Context()
	u, err := s.ProvisionUser(ctx, "synthetic-history")
	if err != nil {
		b.Fatal(err)
	}
	clock := func() time.Time { return ledgerNow }
	initial, err := s.SavingsState(ctx, u.ID, clock)
	if err != nil {
		b.Fatal(err)
	}
	version := initial.Version
	write := func(cmd savings.Command) savings.Receipt {
		b.Helper()
		cmd.ID, cmd.ExpectedVersion = uuid.New(), version
		r, err := s.ApplySavings(ctx, u.ID, cmd, clock)
		if err != nil {
			b.Fatal(err)
		}
		version = r.State.Version
		return r
	}
	write(savings.Command{Kind: savings.KindReconcile, Amount: deposits})
	id := write(savings.Command{Kind: savings.KindCreate, Name: "Подушка"}).CreatedGoalID
	target := int64(deposits)
	_, err = s.SetGoalTarget(ctx, u.ID, progress.Change{ID: uuid.New(), GoalID: id, Target: &target}, clock)
	if err != nil {
		b.Fatal(err)
	}
	for range deposits {
		write(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: id, Amount: 1}}})
	}
	b.ReportAllocs()
	for b.Loop() {
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			b.Fatal(err)
		}
		got, err := earnedBadges(ctx, tx, u.ID)
		if err != nil || len(got) != 4 || got[3].Kind != "first" || got[3].GoalID != id {
			_ = tx.Rollback()
			b.Fatalf("expected exactly four awards after %d deposits, got %d: %v", deposits, len(got), err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(deposits, "deposits/op")
}
