package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func goalPlanSettings(ctx context.Context, tx *sql.Tx, owner, goal uuid.UUID) (repository.GoalPlanSnapshot, error) {
	var plan repository.GoalPlanSnapshot
	var created time.Time
	var archived bool
	var deadline *string
	err := tx.QueryRowContext(ctx, `SELECT p.created_at,p.archived_at IS NOT NULL,COALESCE(h.sequence,0),h.monthly_kopecks,h.deadline
 FROM savings_pockets p LEFT JOIN goal_savings_plans h ON h.user_id=p.user_id AND h.goal_id=p.id
 WHERE p.user_id=? AND p.id=? AND p.kind='GOAL' ORDER BY h.sequence DESC LIMIT 1`, owner, goal).
		Scan(&created, &archived, &plan.Sequence, &plan.Monthly, &deadline)
	if err != nil {
		return plan, normalize(err)
	}
	if archived {
		return plan, savings.Conflict("GOAL_ARCHIVED", "restore the goal first")
	}
	plan.Created = domain.DateFromTime(created)
	if deadline != nil {
		d, err := domain.ParseDate(*deadline)
		if err != nil {
			return plan, err
		}
		plan.Deadline = &d
	}
	return plan, nil
}

func (s *Store) GoalSavingsPlan(ctx context.Context, owner, goal uuid.UUID, clock func() time.Time) (repository.GoalPlanSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return repository.GoalPlanSnapshot{}, err
	}
	defer tx.Rollback()

	plan, err := goalPlanSettings(ctx, tx, owner, goal)
	if err != nil {
		return plan, err
	}
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return plan, err
	}
	state, err := savingsStateTx(ctx, tx, owner, uuid.Nil, rev, clock().UTC())
	if err != nil {
		return plan, err
	}
	plan.Version = state.Version
	plan.Today = domain.DateFromTime(state.AsOf)
	plan.Balance = state.Goals[goal].Balance
	err = tx.QueryRowContext(ctx, `SELECT sequence,amount FROM goal_targets
 WHERE user_id=? AND goal_id=? ORDER BY sequence DESC LIMIT 1`, owner, goal).Scan(&plan.TargetSequence, &plan.Target)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return plan, err
	}
	return plan, tx.Commit()
}

func (s *Store) SetGoalSavingsPlan(ctx context.Context, owner uuid.UUID, c domain.GoalPlanChange, clock func() time.Time) (int64, error) {
	if err := c.Validate(); err != nil {
		return 0, err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var seq int64
	var match bool
	err = tx.QueryRowContext(ctx, `SELECT sequence,goal_id=? AND monthly_kopecks IS ? AND deadline IS ?
 FROM goal_savings_plans WHERE user_id=? AND command_id=?`, c.GoalID, c.Monthly, c.Deadline, owner, c.ID).Scan(&seq, &match)
	if err == nil {
		if !match || c.Expected != seq-1 {
			return 0, savings.Conflict("COMMAND_ID_REUSED", "different savings plan command")
		}
		return seq, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	plan, err := goalPlanSettings(ctx, tx, owner, c.GoalID)
	if err != nil {
		return 0, err
	}
	if plan.Sequence != c.Expected {
		return 0, savings.Conflict("STALE_VERSION", "savings plan has changed")
	}
	if c.Deadline != nil && *c.Deadline < plan.Created.String() {
		return 0, domain.Validation("deadline", "must not precede goal creation")
	}
	if plan.Sequence == math.MaxInt64 {
		return 0, domain.CalculationOverflow()
	}
	seq = plan.Sequence + 1
	err = affected(tx.ExecContext(ctx, `INSERT INTO goal_savings_plans
 (user_id,goal_id,sequence,command_id,monthly_kopecks,deadline,changed_at)
 VALUES(?,?,?,?,?,?,?)`, owner, c.GoalID, seq, c.ID, c.Monthly, c.Deadline, clock().UTC()))
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return seq, nil
}
