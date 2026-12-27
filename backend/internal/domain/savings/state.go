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
}

// BuildState projects the owner's ledger through now. Reconciliations set
// only the free balance, so goals retain their entire transfer history.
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
		return State{}, errors.New("transfer references an unknown savings goal")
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
	return State{
		Result: result, GoalsInfo: info, AsOf: now,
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
