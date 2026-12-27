package sqlite

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Measure a constant journal length as the number of goals per receipt grows.
func BenchmarkSavingsState(b *testing.B) {
	for _, n := range []int{10, 100} {
		b.Run(fmt.Sprintf("%d_goals", n), func(b *testing.B) {
			ctx := b.Context()
			s, err := Open(filepath.Join(b.TempDir(), "read.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			u, err := s.ProvisionUser(ctx, "synthetic")
			if err != nil {
				b.Fatal(err)
			}
			clock := func() time.Time { return ledgerNow }
			state, err := s.SavingsState(ctx, u.ID, clock)
			if err != nil {
				b.Fatal(err)
			}
			apply := func(cmd savings.Command) savings.Receipt {
				cmd.ID, cmd.ExpectedVersion = uuid.New(), state.Version
				r, err := s.ApplySavings(ctx, u.ID, cmd, clock)
				if err != nil {
					b.Fatal(err)
				}
				state = r.State
				return r
			}
			ids := make([]uuid.UUID, n)
			for i := range ids {
				ids[i] = apply(savings.Command{Kind: savings.KindCreate, Name: fmt.Sprintf("Цель %d", i)}).CreatedGoalID
			}
			for i := range 100 {
				apply(savings.Command{Kind: savings.KindMove, FromGoalID: ids[i%n], ToGoalID: ids[(i+1)%n], Amount: 1})
			}
			var bytes float64
			if err := s.db.QueryRowContext(ctx, "SELECT avg(length(CAST(receipt_json AS BLOB))) FROM savings_commands WHERE kind='MOVE'").Scan(&bytes); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := s.SavingsState(ctx, u.ID, clock); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(bytes, "B/receipt")
		})
	}
}
