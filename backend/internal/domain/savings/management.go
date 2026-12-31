package savings

import (
	"strings"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// GoalName resolves a validated create (nil ID) or rename request against
// the entire profile, including the names reserved by archived goals.
func (s State) GoalName(id uuid.UUID, name string) (string, error) {
	if id != uuid.Nil {
		if _, err := s.active(id); err != nil {
			return "", err
		}
	}
	name = strings.TrimSpace(name)
	for _, goal := range s.GoalsInfo {
		if goal.ID != id && strings.EqualFold(name, strings.TrimSpace(goal.Name)) {
			return "", conflict("GOAL_NAME_TAKEN", "goal name is already in use")
		}
	}
	return name, nil
}

func (s State) CheckArchive(id uuid.UUID, ledger domain.FinancialSnapshot) error {
	goal, err := s.active(id)
	if err != nil {
		return err
	}
	if goal.Balance != 0 {
		return conflict("GOAL_NOT_EMPTY", "goal balance must be zero")
	}
	// A rolled-back clock can hide a deposit and a subsequent withdrawal.
	// Even when they cancel, the goal was not empty between the postings.
	for _, transfer := range ledger.Transfers {
		if (transfer.FromGoalID == id || transfer.ToGoalID == id) && transfer.EffectiveAt.After(s.AsOf) {
			return conflict("GOAL_NOT_EMPTY", "goal has recorded transfers after the current time")
		}
	}
	for _, facts := range [][]domain.EventOccurrence{ledger.Occurrences, ledger.LegacyFacts} {
		for _, fact := range facts {
			if fact.FundingGoalID == id && fact.Status == domain.OccurrenceConfirmed &&
				fact.EffectiveAt != nil && fact.EffectiveAt.After(s.AsOf) {
				return conflict("GOAL_NOT_EMPTY", "goal has recorded expenses after the current time")
			}
		}
	}
	for _, plan := range s.Plans {
		if plan.PlannedGoalID == id {
			return conflict("GOAL_HAS_PLANS", "goal has open expense plans")
		}
	}
	return nil
}

func (s State) CheckRestore(id uuid.UUID) error {
	goal, ok := s.Goals[id]
	if !ok {
		return domain.ErrNotFound
	}
	if !goal.Archived {
		return conflict("GOAL_ALREADY_ACTIVE", "goal is already active")
	}
	return nil
}
