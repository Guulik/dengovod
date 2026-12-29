package sqlite

import (
	"context"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Keep the last revision even when the monthly amount was cleared.
func (s *Store) SalaryTemplate(ctx context.Context, owner uuid.UUID) ([]savings.Line, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,h.monthly_kopecks
 FROM savings_pockets p JOIN goal_savings_plans h ON h.user_id=p.user_id AND h.goal_id=p.id
 AND h.sequence=(SELECT MAX(sequence) FROM goal_savings_plans WHERE user_id=p.user_id AND goal_id=p.id)
 WHERE p.user_id=? AND p.kind='GOAL' AND p.archived_at IS NULL AND h.monthly_kopecks > 0
 ORDER BY p.created_at,p.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []savings.Line
	for rows.Next() {
		var l savings.Line
		if err = rows.Scan(&l.GoalID, &l.Amount); err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	return lines, rows.Err()
}
