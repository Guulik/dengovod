package savings_test

import (
	"errors"
	"maps"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

var (
	rent     = uuid.UUID{1}
	phone    = uuid.UUID{2}
	absent   = uuid.UUID{3}
	archived = uuid.UUID{4}
)

func balances(free, first, second int64) savings.Snapshot {
	return savings.Snapshot{Free: &free, Goals: map[uuid.UUID]savings.Goal{
		rent: {Balance: first}, phone: {Balance: second}, archived: {Archived: true},
	}}
}

func checkResult(t *testing.T, got savings.Result, err error, free, first, second, inGoals, total, expense int64) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	want := savings.Result{Snapshot: balances(free, first, second), InGoals: inGoals, Total: &total, Expense: expense}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, free %v, total %v; want %+v, free %d, total %d", got, amount(got.Free), amount(got.Total), want, free, total)
	}
}

func amount(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func rejected(t *testing.T, result savings.Result, err, kind error, code string) {
	t.Helper()
	if !errors.Is(err, kind) || !reflect.DeepEqual(result, savings.Result{}) {
		t.Fatalf("expected %v without a partial result, got %+v, %v", kind, result, err)
	}
	if code != "" {
		var detail *domain.DomainError
		if !errors.As(err, &detail) || detail.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
}

func TestSavingsControlExample(t *testing.T) {
	const rub = 100
	start := balances(100_000*rub, 0, 0)
	allocated, err := savings.Allocate(start, savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: 30_000 * rub}, {GoalID: phone, Amount: 20_000 * rub}}})
	checkResult(t, allocated, err, 50_000*rub, 30_000*rub, 20_000*rub, 50_000*rub, 100_000*rub, 0)
	returned, err := savings.Return(allocated.Snapshot, savings.ReturnRequest{GoalID: rent, Amount: 5_000 * rub})
	checkResult(t, returned, err, 55_000*rub, 25_000*rub, 20_000*rub, 45_000*rub, 100_000*rub, 0)
	moved, err := savings.Move(returned.Snapshot, savings.Movement{FromGoalID: phone, ToGoalID: rent, Amount: 3_000 * rub})
	checkResult(t, moved, err, 55_000*rub, 28_000*rub, 17_000*rub, 45_000*rub, 100_000*rub, 0)
	spent, err := savings.Spend(moved.Snapshot, savings.Purchase{GoalID: phone, Amount: 10_000 * rub})
	checkResult(t, spent, err, 55_000*rub, 28_000*rub, 7_000*rub, 35_000*rub, 90_000*rub, 10_000*rub)
}

func TestAllocateAllOrNothing(t *testing.T) {
	s := balances(100, 0, 0)
	for _, tc := range []struct {
		name string
		last savings.Line
		kind error
		code string
	}{
		{"over by one", savings.Line{GoalID: phone, Amount: 41}, domain.ErrConflict, "INSUFFICIENT_FREE"},
		{"duplicate", savings.Line{GoalID: rent, Amount: 40}, domain.ErrValidation, ""},
		{"missing", savings.Line{GoalID: absent, Amount: 40}, domain.ErrNotFound, ""},
		{"archived", savings.Line{GoalID: archived, Amount: 40}, domain.ErrConflict, "GOAL_ARCHIVED"},
		{"empty ID", savings.Line{Amount: 40}, domain.ErrValidation, ""},
		{"invalid amount", savings.Line{GoalID: phone}, domain.ErrValidation, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := []savings.Line{{GoalID: rent, Amount: 60}, tc.last}
			original := slices.Clone(lines)
			result, err := savings.Allocate(s, savings.Allocation{Lines: lines})
			rejected(t, result, err, tc.kind, tc.code)
			if !slices.Equal(lines, original) || !reflect.DeepEqual(s, balances(100, 0, 0)) {
				t.Fatal("failed batch altered caller data")
			}
		})
	}
	result, err := savings.Allocate(s, savings.Allocation{})
	rejected(t, result, err, domain.ErrValidation, "")
	result, err = savings.Allocate(s, savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: 60}, {GoalID: phone, Amount: 40}}})
	checkResult(t, result, err, 0, 60, 40, 100, 100, 0)
}

func TestAllocateDoesNotRetainOrReorderLines(t *testing.T) {
	s := balances(10, 0, 0)
	lines := []savings.Line{{GoalID: phone, Amount: 3}, {GoalID: rent, Amount: 1}}
	before := slices.Clone(lines)
	got, err := savings.Allocate(s, savings.Allocation{Lines: lines})
	if !slices.Equal(lines, before) {
		t.Fatal("changed input lines")
	}
	clear(lines)
	checkResult(t, got, err, 6, 1, 3, 4, 10, 0)
}

func TestAllocateNeedsPositiveFreeBalance(t *testing.T) {
	for _, n := range []int64{0, -1, -domain.MaxMoney} {
		got, err := savings.Allocate(balances(n, 0, 0), savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: 1}}})
		rejected(t, got, err, domain.ErrConflict, "INSUFFICIENT_FREE")
	}
}

func TestReturnLimit(t *testing.T) {
	s := balances(500, 99, 0)
	got, err := savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 100})
	rejected(t, got, err, domain.ErrConflict, "INSUFFICIENT_GOAL")
	got, err = savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 99})
	checkResult(t, got, err, 599, 0, 0, 0, 599, 0)
	for _, free := range []int64{0, -1} {
		got, err = savings.Return(balances(free, 2, 0), savings.ReturnRequest{GoalID: rent, Amount: 1})
		checkResult(t, got, err, free+1, 1, 0, 1, free+2, 0)
	}
}

func TestMoveCanOverdrawButReturnCannot(t *testing.T) {
	s := balances(100, 0, 0)
	for n := int64(1); n <= 2; n++ {
		got, err := savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 1})
		rejected(t, got, err, domain.ErrConflict, "INSUFFICIENT_GOAL")
		got, err = savings.Move(s, savings.Movement{FromGoalID: rent, ToGoalID: phone, Amount: 1})
		checkResult(t, got, err, 100, -n, n, 0, 100, 0)
		s = got.Snapshot
	}
	got, err := savings.Move(s, savings.Movement{FromGoalID: rent, ToGoalID: rent, Amount: 1})
	rejected(t, got, err, domain.ErrValidation, "")
}

func TestSpendUsesOnlyGoalOnce(t *testing.T) {
	got, err := savings.Spend(balances(-1, 1, 0), savings.Purchase{GoalID: rent, Amount: 3})
	checkResult(t, got, err, -1, -2, 0, -2, -3, 3)
	got, err = savings.Spend(got.Snapshot, savings.Purchase{GoalID: rent, Amount: 1})
	checkResult(t, got, err, -1, -3, 0, -3, -4, 1)
}

func TestUnknownFreeAndTotal(t *testing.T) {
	s := balances(0, 2, 0)
	s.Free = nil
	got, err := savings.Allocate(s, savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: 1}}})
	rejected(t, got, err, domain.ErrAnchorRequired, "")
	got, err = savings.Return(s, savings.ReturnRequest{GoalID: rent, Amount: 1})
	if err != nil || got.Free != nil || got.Total != nil || got.InGoals != 1 {
		t.Fatalf("return: %+v %v", got, err)
	}
	got, err = savings.Move(got.Snapshot, savings.Movement{FromGoalID: rent, ToGoalID: phone, Amount: 2})
	if err != nil || got.Free != nil || got.Total != nil || got.InGoals != 1 || got.Goals[rent].Balance != -1 {
		t.Fatalf("move: %+v %v", got, err)
	}
	got, err = savings.Spend(got.Snapshot, savings.Purchase{GoalID: phone, Amount: 3})
	if err != nil || got.Free != nil || got.Total != nil || got.InGoals != -2 || got.Expense != 3 {
		t.Fatalf("spend: %+v %v", got, err)
	}
}

// Exercise the same amount and goal invariants on every entry point.
func TestInvalidAmountsAndGoals(t *testing.T) {
	for name, apply := range map[string]func(savings.Snapshot, uuid.UUID, int64) (savings.Result, error){
		"allocate": func(s savings.Snapshot, id uuid.UUID, n int64) (savings.Result, error) {
			return savings.Allocate(s, savings.Allocation{Lines: []savings.Line{{GoalID: id, Amount: n}}})
		},
		"return": func(s savings.Snapshot, id uuid.UUID, n int64) (savings.Result, error) {
			return savings.Return(s, savings.ReturnRequest{GoalID: id, Amount: n})
		},
		"move source": func(s savings.Snapshot, id uuid.UUID, n int64) (savings.Result, error) {
			return savings.Move(s, savings.Movement{FromGoalID: id, ToGoalID: phone, Amount: n})
		},
		"move destination": func(s savings.Snapshot, id uuid.UUID, n int64) (savings.Result, error) {
			return savings.Move(s, savings.Movement{FromGoalID: phone, ToGoalID: id, Amount: n})
		},
		"spend": func(s savings.Snapshot, id uuid.UUID, n int64) (savings.Result, error) {
			return savings.Spend(s, savings.Purchase{GoalID: id, Amount: n})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := balances(2, 2, 2)
			for _, n := range []int64{math.MinInt64, -1, 0, domain.MaxMoney + 1, math.MaxInt64} {
				got, err := apply(s, rent, n)
				rejected(t, got, err, domain.ErrValidation, "VALIDATION_ERROR")
			}
			got, err := apply(s, uuid.Nil, 1)
			rejected(t, got, err, domain.ErrValidation, "")
			got, err = apply(s, absent, 1)
			rejected(t, got, err, domain.ErrNotFound, "")
			got, err = apply(s, archived, 1)
			rejected(t, got, err, domain.ErrConflict, "GOAL_ARCHIVED")
			if !reflect.DeepEqual(s, balances(2, 2, 2)) {
				t.Fatal("mutation after rejected command")
			}

			got, err = apply(balances(0, 2, domain.MaxMoney), rent, 1)
			rejected(t, got, err, domain.ErrConflict, "CALCULATION_OVERFLOW")

			got, err = apply(s, rent, 1)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(s, balances(2, 2, 2)) {
				t.Fatal("mutation after successful command")
			}
			*s.Free = 99
			delete(s.Goals, archived)
			if *got.Free == 99 || !got.Goals[archived].Archived {
				t.Fatal("result shares caller data")
			}
			*got.Free = 0
			delete(got.Goals, rent)
			if *s.Free != 99 || s.Goals[rent].Balance != 2 {
				t.Fatal("caller shares result data")
			}
		})
	}
}

func TestMoneyBounds(t *testing.T) {
	const m = domain.MaxMoney
	batch := savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: m}, {GoalID: phone, Amount: 1}}}
	result, err := savings.Allocate(balances(m, 0, 0), batch)
	rejected(t, result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	result, err = savings.Allocate(balances(1, m, -1), savings.Allocation{Lines: []savings.Line{{GoalID: rent, Amount: 1}}})
	rejected(t, result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	result, err = savings.Return(balances(m, 1, -1), savings.ReturnRequest{GoalID: rent, Amount: 1})
	rejected(t, result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")

	for _, s := range []savings.Snapshot{balances(0, -m, 0), balances(0, 0, m)} {
		before := maps.Clone(s.Goals)
		result, err = savings.Move(s, savings.Movement{FromGoalID: rent, ToGoalID: phone, Amount: 1})
		rejected(t, result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
		if !maps.Equal(before, s.Goals) {
			t.Fatal("overflow changed transfer endpoints")
		}
	}

	for _, s := range []savings.Snapshot{
		balances(0, -m, 0),   // goal underflow
		balances(1, 0, -m),   // goal sum underflow, total still fits
		balances(-m, 0, 0),   // total underflow
		balances(m+1, -1, 0), // invalid free balance
		balances(0, m+1, -1), // invalid initial goal, even if the purchase would repair it
		balances(-1, m, 1),   // invalid initial sum
		balances(m, 1, 0),    // invalid initial total
	} {
		result, err = savings.Spend(s, savings.Purchase{GoalID: rent, Amount: 1})
		rejected(t, result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	}
	result, err = savings.Allocate(balances(m, 0, 0), savings.Allocation{Lines: batch.Lines[:1]})
	checkResult(t, result, err, 0, m, 0, m, m, 0)
	result, err = savings.Return(result.Snapshot, savings.ReturnRequest{GoalID: rent, Amount: m})
	checkResult(t, result, err, m, 0, 0, 0, m, 0)
	result, err = savings.Move(result.Snapshot, savings.Movement{FromGoalID: rent, ToGoalID: phone, Amount: m})
	checkResult(t, result, err, m, -m, m, 0, m, 0)
	result, err = savings.Spend(result.Snapshot, savings.Purchase{GoalID: phone, Amount: m})
	checkResult(t, result, err, m, -m, 0, -m, 0, m)
}

func TestSignedGoalSumIndependentOfOrder(t *testing.T) {
	const m = domain.MaxMoney
	for _, order := range [][]int64{{m, m, -m}, {-m, m, m}, {m, -m, m}} {
		s := balances(0, order[0], order[1])
		s.Goals[uuid.UUID{5}] = savings.Goal{Balance: order[2]}
		buyer := uuid.UUID{6}
		s.Goals[buyer] = savings.Goal{}
		for range 32 {
			result, err := savings.Spend(s, savings.Purchase{GoalID: buyer, Amount: 1})
			if err != nil || result.InGoals != m-1 || *result.Total != m-1 {
				t.Fatalf("canceling balances: %+v %v", result, err)
			}
		}
	}
	// 2048 * (2^53 - 1) wraps to -2048 in int64. It must not pass as a small balance.
	s := balances(0, 0, 0)
	for i := range 2048 {
		s.Goals[uuid.UUID{6, byte(i >> 8), byte(i)}] = savings.Goal{Balance: m}
	}
	got, err := savings.Spend(s, savings.Purchase{GoalID: rent, Amount: 1})
	rejected(t, got, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
}
