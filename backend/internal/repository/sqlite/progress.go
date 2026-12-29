package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func (s *Store) ProgressSnapshot(ctx context.Context, owner uuid.UUID, clock func() time.Time) (savings.State, map[uuid.UUID]progress.Target, error) {
	var empty savings.State
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, nil, err
	}
	defer tx.Rollback()
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return empty, nil, err
	}
	state, err := savingsStateTx(ctx, tx, owner, uuid.Nil, rev, clock().UTC())
	if err != nil {
		return empty, nil, err
	}
	targets := make(map[uuid.UUID]progress.Target)
	err = readRows(ctx, tx, `SELECT t.goal_id,t.sequence,t.amount FROM goal_targets t
 WHERE t.user_id=? AND t.sequence=(SELECT MAX(s.sequence) FROM goal_targets s
 WHERE s.user_id=t.user_id AND s.goal_id=t.goal_id)`, owner, func(rows *sql.Rows) error {
		var id uuid.UUID
		var t progress.Target
		if err := rows.Scan(&id, &t.Sequence, &t.Amount); err != nil {
			return err
		}
		targets[id] = t
		return nil
	})
	if err != nil {
		return empty, nil, err
	}
	return state, targets, tx.Commit()
}

func (s *Store) SetGoalTarget(ctx context.Context, owner uuid.UUID, c progress.Change, clock func() time.Time) (int64, error) {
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
	err = tx.QueryRowContext(ctx, `SELECT sequence,goal_id=? AND amount IS ? FROM goal_targets
 WHERE user_id=? AND command_id=?`, c.GoalID, c.Target, owner, c.ID).Scan(&seq, &match)
	if err == nil {
		if !match || c.Expected != seq-1 {
			return 0, savings.Conflict("COMMAND_ID_REUSED", "different target command")
		}
		return seq, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	var archived bool
	err = tx.QueryRowContext(ctx, `SELECT archived_at IS NOT NULL,
 COALESCE((SELECT MAX(sequence) FROM goal_targets WHERE user_id=p.user_id AND goal_id=p.id),0)
 FROM savings_pockets p WHERE user_id=? AND id=? AND kind='GOAL'`, owner, c.GoalID).Scan(&archived, &seq)
	if err != nil {
		return 0, normalize(err)
	}
	if archived {
		return 0, savings.Conflict("GOAL_ARCHIVED", "restore the goal first")
	}
	if c.Expected != seq {
		return 0, savings.Conflict("STALE_VERSION", "target has changed")
	}
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	err = affected(tx.ExecContext(ctx, `INSERT INTO goal_targets
 (user_id,goal_id,sequence,command_id,amount,financial_revision,changed_at)
 VALUES(?,?,?,?,?,?,?)`, owner, c.GoalID, seq+1, c.ID, c.Target, rev, clock().UTC()))
	if err != nil {
		return 0, err
	}
	return seq + 1, tx.Commit()
}
