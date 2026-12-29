package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/planning"
	"github.com/google/uuid"
)

func (s *Store) PlanningSnapshot(ctx context.Context, owner uuid.UUID, clock func() time.Time) (planning.Snapshot, error) {
	var out planning.Snapshot
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out.Ledger, err = financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return planning.Snapshot{}, err
	}
	out.Now = clock().UTC()
	err = readRows(ctx, tx, `SELECT p.id,p.name,p.created_at,p.archived_at IS NOT NULL,t.amount,h.monthly_kopecks,h.deadline
 FROM savings_pockets p
 LEFT JOIN goal_targets t ON t.user_id=p.user_id AND t.goal_id=p.id AND t.sequence=(
 SELECT MAX(sequence) FROM goal_targets WHERE user_id=p.user_id AND goal_id=p.id)
 LEFT JOIN goal_savings_plans h ON h.user_id=p.user_id AND h.goal_id=p.id AND h.sequence=(
 SELECT MAX(sequence) FROM goal_savings_plans WHERE user_id=p.user_id AND goal_id=p.id)
 WHERE p.user_id=? AND p.kind='GOAL' ORDER BY p.created_at,p.id`, owner, func(rows *sql.Rows) error {
		var g planning.Goal
		var created time.Time
		var deadline *string
		if err := rows.Scan(&g.ID, &g.Name, &created, &g.Archived, &g.Target, &g.Monthly, &deadline); err != nil {
			return err
		}
		g.Created = domain.DateFromTime(created)
		if deadline != nil {
			date, err := domain.ParseDate(*deadline)
			if err != nil {
				return err
			}
			g.Deadline = &date
		}
		out.Goals = append(out.Goals, g)
		return nil
	})
	if err != nil {
		return planning.Snapshot{}, err
	}
	return out, tx.Commit()
}
