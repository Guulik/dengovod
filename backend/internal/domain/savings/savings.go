// Package savings calculates one action on a single owner's snapshot.
// All amounts are in kopecks. The caller supplies the snapshot and handles persistence.
package savings

import (
	"maps"
	"math/big"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Goal struct {
	Balance  int64
	Archived bool
}

type Snapshot struct {
	Free  *int64 // nil until the first reconciliation
	Goals map[uuid.UUID]Goal
}

// Result owns its updated snapshot. Expense is the single purchase amount
// already reflected in the balances, or zero for an internal transfer.
type Result struct {
	Snapshot
	InGoals int64
	Total   *int64
	Expense int64
}

type Line struct {
	GoalID uuid.UUID
	Amount int64
}

type Allocation struct{ Lines []Line }

type ReturnRequest struct {
	GoalID uuid.UUID
	Amount int64
}

type Movement struct {
	FromGoalID, ToGoalID uuid.UUID
	Amount               int64
}

type Purchase struct {
	GoalID uuid.UUID
	Amount int64
}

func conflict(code, message string) error {
	return &domain.DomainError{Code: code, Message: message, Err: domain.ErrConflict}
}

func checkAmount(amount int64) error {
	if amount < 1 || amount > domain.MaxMoney {
		return domain.Validation("amount", "must be positive and within the supported money range")
	}
	return nil
}

func (s Snapshot) active(id uuid.UUID) (Goal, error) {
	if id == uuid.Nil {
		return Goal{}, domain.Validation("goal_id", "goal ID is required")
	}
	goal, ok := s.Goals[id]
	if !ok {
		return Goal{}, domain.ErrNotFound
	}
	if goal.Archived {
		return Goal{}, conflict("GOAL_ARCHIVED", "goal is archived")
	}
	return goal, nil
}

func (s Snapshot) totals() (Result, error) {
	// Signed balances can cancel. A partial map sum can exceed even int64
	// while every balance and the final sum are representable.
	var sum, term big.Int
	for _, g := range s.Goals {
		if g.Balance < -domain.MaxMoney || g.Balance > domain.MaxMoney {
			return Result{}, domain.CalculationOverflow()
		}
		sum.Add(&sum, term.SetInt64(g.Balance))
	}
	if !sum.IsInt64() {
		return Result{}, domain.CalculationOverflow()
	}
	inGoals := sum.Int64()
	if inGoals < -domain.MaxMoney || inGoals > domain.MaxMoney {
		return Result{}, domain.CalculationOverflow()
	}
	result := Result{Snapshot: s, InGoals: inGoals}
	if s.Free != nil {
		total, err := domain.AddMoney(*s.Free, inGoals)
		if err != nil {
			return Result{}, err
		}
		result.Total = &total
	}
	return result, nil
}

func (s Snapshot) copyForUpdate() (Snapshot, error) {
	if _, err := s.totals(); err != nil {
		return Snapshot{}, err
	}
	next := Snapshot{Goals: maps.Clone(s.Goals)}
	if s.Free != nil {
		free := *s.Free
		next.Free = &free
	}
	return next, nil
}

func (s Snapshot) changeGoal(id uuid.UUID, delta int64) error {
	goal, err := s.active(id)
	if err != nil {
		return err
	}
	goal.Balance, err = domain.AddMoney(goal.Balance, delta)
	if err != nil {
		return err
	}
	s.Goals[id] = goal
	return nil
}

// Allocate distributes part or all of a known free balance in one batch.
func Allocate(s Snapshot, request Allocation) (Result, error) {
	if len(request.Lines) == 0 {
		return Result{}, domain.Validation("lines", "at least one allocation is required")
	}
	if s.Free == nil {
		return Result{}, domain.ErrAnchorRequired
	}
	next, err := s.copyForUpdate()
	if err != nil {
		return Result{}, err
	}
	seen := make(map[uuid.UUID]bool, len(request.Lines))
	var sum int64
	for _, line := range request.Lines {
		if err := checkAmount(line.Amount); err != nil {
			return Result{}, err
		}
		if seen[line.GoalID] {
			return Result{}, domain.Validation("lines", "duplicate goal")
		}
		seen[line.GoalID] = true
		sum, err = domain.AddMoney(sum, line.Amount)
		if err != nil {
			return Result{}, err
		}
		if err := next.changeGoal(line.GoalID, line.Amount); err != nil {
			return Result{}, err
		}
	}
	if sum > *s.Free {
		return Result{}, conflict("INSUFFICIENT_FREE", "not enough free money")
	}
	*next.Free, err = domain.AddMoney(*next.Free, -sum)
	if err != nil {
		return Result{}, err
	}
	return next.totals()
}

// Return can only draw on a positive goal balance. Unknown free money stays unknown.
func Return(s Snapshot, request ReturnRequest) (Result, error) {
	if err := checkAmount(request.Amount); err != nil {
		return Result{}, err
	}
	next, err := s.copyForUpdate()
	if err != nil {
		return Result{}, err
	}
	goal, err := s.active(request.GoalID)
	if err != nil {
		return Result{}, err
	}
	if request.Amount > goal.Balance {
		return Result{}, conflict("INSUFFICIENT_GOAL", "not enough money in goal")
	}
	goal.Balance, err = domain.AddMoney(goal.Balance, -request.Amount)
	if err != nil {
		return Result{}, err
	}
	next.Goals[request.GoalID] = goal
	if next.Free != nil {
		*next.Free, err = domain.AddMoney(*next.Free, request.Amount)
		if err != nil {
			return Result{}, err
		}
	}
	return next.totals()
}

// Move permits a negative source balance and preserves the sum of goals.
func Move(s Snapshot, request Movement) (Result, error) {
	if err := checkAmount(request.Amount); err != nil {
		return Result{}, err
	}
	if request.FromGoalID == request.ToGoalID {
		return Result{}, domain.Validation("to_goal_id", "goals must differ")
	}
	next, err := s.copyForUpdate()
	if err != nil {
		return Result{}, err
	}
	if err := next.changeGoal(request.FromGoalID, -request.Amount); err != nil {
		return Result{}, err
	}
	if err := next.changeGoal(request.ToGoalID, request.Amount); err != nil {
		return Result{}, err
	}
	return next.totals()
}

// Spend records the effect of a purchase even if the goal becomes negative.
func Spend(s Snapshot, request Purchase) (Result, error) {
	if err := checkAmount(request.Amount); err != nil {
		return Result{}, err
	}
	next, err := s.copyForUpdate()
	if err != nil {
		return Result{}, err
	}
	if err := next.changeGoal(request.GoalID, -request.Amount); err != nil {
		return Result{}, err
	}
	result, err := next.totals()
	if err != nil {
		return Result{}, err
	}
	result.Expense = request.Amount
	return result, nil
}
