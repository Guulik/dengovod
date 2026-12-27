package savings_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Start with opposite signed balances. Moving money out and back around a
// purchase must leave the same balances as the purchase alone.
func TestAcceptanceSignedRoundTrips(t *testing.T) {
	for _, k := range []int64{1, 99, 100, 101, 1_000_003, domain.MaxMoney / 2} {
		for _, free := range []*int64{nil, new(int64(-1)), new(int64(0)), new(k)} {
			t.Run(fmt.Sprintf("k=%d/free=%v", k, amount(free)), func(t *testing.T) {
				start := balances(0, k, -k)
				start.Free = free
				// Initial capital equals free. Only a purchase changes it.
				check := func(got savings.Result, err error, a, b, returned, spent, expense int64) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
					want := balances(0, a, b)
					var total *int64
					if free == nil {
						want.Free = nil
					} else {
						want.Free = new(*free + returned)
						total = new(*free - spent)
					}
					if !reflect.DeepEqual(got.Snapshot, want) || got.InGoals != -returned-spent ||
						!reflect.DeepEqual(got.Total, total) || got.Expense != expense {
						t.Fatalf("free=%v A=%d B=%d goals=%d total=%v expense=%d; want %v %d %d %d %v %d",
							amount(got.Free), got.Goals[rent].Balance, got.Goals[phone].Balance, got.InGoals, amount(got.Total), got.Expense,
							amount(want.Free), a, b, -returned-spent, amount(total), expense)
					}
				}
				transfer := 2*k + 1
				moved, err := savings.Move(start, savings.Movement{FromGoalID: rent, ToGoalID: phone, Amount: transfer})
				check(moved, err, -k-1, k+1, 0, 0, 0)
				bought, err := savings.Spend(moved.Snapshot, savings.Purchase{GoalID: rent, Amount: k})
				check(bought, err, -transfer, k+1, 0, k, k)
				back, err := savings.Move(bought.Snapshot, savings.Movement{FromGoalID: phone, ToGoalID: rent, Amount: transfer})
				check(back, err, 0, -k, 0, k, 0)
				direct, err := savings.Spend(start, savings.Purchase{GoalID: rent, Amount: k})
				check(direct, err, 0, -k, 0, k, k)

				// Return uses the individual positive goal even when the two goals net to zero.
				bad, err := savings.Return(moved.Snapshot, savings.ReturnRequest{GoalID: phone, Amount: k + 2})
				rejected(t, bad, err, domain.ErrConflict, "INSUFFICIENT_GOAL")
				returned, err := savings.Return(moved.Snapshot, savings.ReturnRequest{GoalID: phone, Amount: k + 1})
				check(returned, err, -k-1, 0, k+1, 0, 0)
				restored, err := savings.Allocate(returned.Snapshot, savings.Allocation{Lines: []savings.Line{{GoalID: phone, Amount: k + 1}}})
				switch {
				case free == nil:
					rejected(t, restored, err, domain.ErrAnchorRequired, "")
				case *free < 0: // the return covered a one-kopeck deficit
					rejected(t, restored, err, domain.ErrConflict, "INSUFFICIENT_FREE")
				default:
					check(restored, err, -k-1, k+1, 0, 0, 0)
				}
			})
		}
	}
}

func TestAcceptanceLastDestinationOverflowAndRetry(t *testing.T) {
	const m = domain.MaxMoney
	third := uuid.UUID{8}
	initial := func() savings.Snapshot {
		s := balances(m, -m, 0)
		s.Goals[third] = savings.Goal{Balance: m - 1}
		return s
	}
	s := initial()
	// Both batches use exactly M. Only the last destination of the first
	// batch overflows, even though the aggregate and capital would fit.
	lines := []savings.Line{{GoalID: rent, Amount: m - 3}, {GoalID: phone, Amount: 1}, {GoalID: third, Amount: 2}}
	failed, err := savings.Allocate(s, savings.Allocation{Lines: lines})
	rejected(t, failed, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	if !reflect.DeepEqual(s, initial()) {
		t.Fatal("failed final credit changed the original snapshot")
	}
	lines[1].Amount, lines[2].Amount = 2, 1
	want := balances(0, -3, 2)
	want.Goals[third] = savings.Goal{Balance: m}
	for range len(lines) {
		got, err := savings.Allocate(s, savings.Allocation{Lines: lines})
		if err != nil || !reflect.DeepEqual(got.Snapshot, want) || got.InGoals != m-1 || got.Total == nil || *got.Total != m-1 || got.Expense != 0 {
			t.Fatalf("corrected allocation depends on line order: %v, error %v", lines, err)
		}
		lines[0], lines[1], lines[2] = lines[1], lines[2], lines[0]
	}
}

// A return can preserve total capital and keep every goal in range while
// taking the sum of goals one kopeck below its lower bound.
func TestAcceptanceReturnAtAggregateFloor(t *testing.T) {
	const m = domain.MaxMoney
	initial := func() savings.Snapshot {
		s := balances(0, 2, -m)
		s.Goals[uuid.UUID{9}] = savings.Goal{Balance: -1}
		return s
	}
	s := initial()
	bad, err := savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 2})
	rejected(t, bad, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	if !reflect.DeepEqual(s, initial()) {
		t.Fatal("aggregate underflow changed the source")
	}
	ok, err := savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 1})
	if err != nil || ok.InGoals != -m || ok.Free == nil || *ok.Free != 1 ||
		ok.Total == nil || *ok.Total != 1-m || ok.Goals[rent].Balance != 1 || ok.Expense != 0 {
		t.Fatalf("return down to -MaxMoney: goals=%d, free=%v, total=%v, err=%v", ok.InGoals, amount(ok.Free), amount(ok.Total), err)
	}
}
