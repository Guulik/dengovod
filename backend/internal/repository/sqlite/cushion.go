package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// Pin the read transaction before sampling the calendar date. Reading
// the ledger can take long enough to cross a Moscow day boundary.
func (s *Store) CushionSnapshot(ctx context.Context, owner, goalID uuid.UUID, clock func() time.Time) (domain.FinancialSnapshot, time.Time, error) {
	var empty domain.FinancialSnapshot
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, time.Time{}, err
	}
	defer tx.Rollback()
	if _, err := savingsRevision(ctx, tx, owner); err != nil {
		return empty, time.Time{}, err
	}
	now := clock().UTC()
	if goalID != uuid.Nil {
		archived, err := sourceArchived(ctx, tx, owner, goalID)
		if err != nil {
			return empty, time.Time{}, err
		}
		if archived {
			return empty, time.Time{}, operationConflict("GOAL_ARCHIVED", "select an active goal")
		}
	}
	snapshot, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return empty, time.Time{}, err
	}
	return snapshot, now, tx.Commit()
}
