package savings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

type GoalInfo struct {
	ID         uuid.UUID
	Name       string
	ArchivedAt *time.Time
}

type State struct {
	Result
	GoalsInfo          []GoalInfo
	Version            string
	AsOf               time.Time
	NeedsBalanceReview bool

	// Read-time projection. Keep the original receipt format stable.
	Revision    int64                    `json:"-"`
	HorizonDate domain.CalendarDate      `json:"-"`
	Plans       []domain.EventOccurrence `json:"-"`
}

// BuildState projects the owner's ledger through now. Reconciliations set
// only the free balance, so goals retain their entire posting history.
func BuildState(ctx context.Context, snapshot domain.FinancialSnapshot, goals []GoalInfo, rev int64, now time.Time) (State, error) {
	input := forecast.FromSnapshot(snapshot, now)
	balances, err := forecast.SavingsBalances(ctx, input)
	if err != nil {
		return State{}, err
	}
	s := Snapshot{Goals: make(map[uuid.UUID]Goal, len(goals))}
	info := slices.Clone(goals)
	for i, goal := range info {
		if err := ctx.Err(); err != nil {
			return State{}, err
		}
		if _, exists := s.Goals[goal.ID]; exists || goal.ID == uuid.Nil {
			return State{}, errors.New("invalid or duplicate savings goal ID")
		}
		if goal.ArchivedAt != nil {
			info[i].ArchivedAt = new(*goal.ArchivedAt)
		}
		s.Goals[goal.ID] = Goal{Balance: balances[goal.ID], Archived: goal.ArchivedAt != nil}
		delete(balances, goal.ID)
	}
	if len(balances) != 0 {
		return State{}, errors.New("posting references an unknown savings goal")
	}
	free, _, err := forecast.EstimatedBalance(ctx, input)
	if err == nil {
		s.Free = &free.Amount
	} else if !errors.Is(err, domain.ErrAnchorRequired) {
		return State{}, err
	}
	result, err := s.totals()
	if err != nil {
		return State{}, err
	}
	horizon, err := forecast.SavingsHorizon(ctx, input)
	if err != nil {
		return State{}, err
	}
	plans := snapshot.OpenGoalPlans()
	for _, plan := range plans {
		if _, ok := s.Goals[plan.PlannedGoalID]; !ok || plan.Kind != domain.EventKindExpense {
			return State{}, errors.New("invalid savings plan source")
		}
	}
	return State{
		Result: result, GoalsInfo: info, AsOf: now,
		Revision: rev, HorizonDate: horizon, Plans: plans,
		Version:            stateVersion(snapshot, rev, now),
		NeedsBalanceReview: snapshot.NeedsBalanceReview,
	}, nil
}

// A revision fixes the set of ledger entries. Within it the count changes
// only when the clock crosses a posting, even if the amounts cancel.
func stateVersion(snapshot domain.FinancialSnapshot, rev int64, now time.Time) string {
	posted := 0
	for _, anchor := range snapshot.Anchors {
		if !anchor.AnchoredAt.After(now) {
			posted++
		}
	}
	for _, facts := range [][]domain.EventOccurrence{snapshot.Occurrences, snapshot.LegacyFacts} {
		for _, fact := range facts {
			if fact.Status == domain.OccurrenceConfirmed && fact.EffectiveAt != nil && !fact.EffectiveAt.After(now) {
				posted++
			}
		}
	}
	for _, movement := range snapshot.Transfers {
		if !movement.EffectiveAt.After(now) {
			posted++
		}
	}
	key := fmt.Sprintf("%s/%d/%s/%d", snapshot.Settings.UserID, rev, domain.DateFromTime(now), posted)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// ReceiptState omits the live projection so the first answer and a replay
// from the immutable receipt contain exactly the same fields.
func (s State) ReceiptState() State {
	s.Revision = 0
	s.HorizonDate = domain.CalendarDate{}
	s.Plans = nil
	return s
}

// ForecastGoal includes overdue obligations. A proposed replacement
// supersedes only its own stable key, even after a change of date.
func (s State) ForecastGoal(goalID uuid.UUID, through domain.CalendarDate, exclude *domain.OperationKey, extra int64) (int64, []domain.EventOccurrence, error) {
	goal, err := s.active(goalID)
	if err != nil {
		return 0, nil, err
	}
	if extra < 0 || extra > domain.MaxMoney {
		return 0, nil, domain.Validation("amount", "proposed expense is out of range")
	}
	balance, err := domain.AddMoney(goal.Balance, -extra)
	if err != nil {
		return 0, nil, err
	}
	var included []domain.EventOccurrence
	for _, plan := range s.Plans {
		if plan.PlannedGoalID != goalID || plan.Necessity != domain.NecessityRequired ||
			plan.PlanDate().After(through) || exclude != nil && plan.OperationKey() == *exclude {
			continue
		}
		balance, err = domain.AddMoney(balance, -plan.Amount.Amount)
		if err != nil {
			return 0, nil, err
		}
		included = append(included, plan)
	}
	return balance, included, nil
}
