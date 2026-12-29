package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Each call is independent. The local adapter owns permission and approval,
// while the database checks the binding under the same lock as the receipt.
type agentWrite struct {
	guard  repository.AgentGuard
	at     time.Time
	result repository.AgentResult
}

func (s *Store) AgentSavings(ctx context.Context, owner uuid.UUID, cmd savings.Command, guard repository.AgentGuard, clock func() time.Time) (repository.AgentResult, error) {
	a := agentWrite{guard: guard}
	receipt, err := s.applySavings(ctx, owner, cmd, clock, &a)
	if err != nil {
		return repository.AgentResult{}, err
	}
	a.result.GoalID = receipt.CreatedGoalID
	return a.result, nil
}

func (s *Store) AgentOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand, guard repository.AgentGuard, clock func() time.Time) (repository.AgentResult, error) {
	a := agentWrite{guard: guard}
	receipt, err := s.executeOperation(ctx, owner, cmd, clock, &a)
	if err != nil {
		return repository.AgentResult{}, err
	}
	a.result.OperationID = receipt.OperationID
	return a.result, nil
}

// Restored databases can still contain receipts for the previous dataset.
func checkDataset(ctx context.Context, tx *sql.Tx, expected uuid.UUID) error {
	var current string
	if err := tx.QueryRowContext(ctx, "SELECT dataset_id FROM dataset_identity WHERE singleton=1 AND (SELECT count(*) FROM dataset_identity)=1").Scan(&current); err != nil {
		return err
	}
	if expected == uuid.Nil || current != expected.String() {
		return operationConflict("DATASET_CHANGED", "dataset changed since command was prepared")
	}
	return nil
}

// Both command families share the MCP idempotency namespace. Their own
// canonical replay checks run next, under the same SQLite writer lock.
func (a *agentWrite) begin(ctx context.Context, tx *sql.Tx, clock func() time.Time, owner, id uuid.UUID, isSavings bool) error {
	if err := checkDataset(ctx, tx, a.guard.DatasetID); err != nil {
		return err
	}
	query := "SELECT EXISTS(SELECT 1 FROM savings_commands WHERE user_id=? AND command_id=?)"
	if isSavings {
		query = "SELECT EXISTS(SELECT 1 FROM operation_commands WHERE user_id=? AND command_id=?)"
	}
	var used bool
	if err := tx.QueryRowContext(ctx, query, owner, id).Scan(&used); err != nil {
		return err
	}
	if used {
		return operationConflict("COMMAND_ID_REUSED", "command belongs to another action")
	}
	a.at = clock().UTC()
	return a.checkExpiry(a.at)
}

func (a *agentWrite) checkExpiry(now time.Time) error {
	if now.IsZero() || !now.Before(a.guard.Expires) {
		return operationConflict("PREVIEW_EXPIRED", "permission or preview expired")
	}
	return nil
}

func (a *agentWrite) replay(clock func() time.Time) error {
	if err := a.checkExpiry(clock()); err != nil {
		return err
	}
	a.result = repository.AgentResult{Replay: true}
	return nil
}

func (a *agentWrite) commandTime(clock func() time.Time) time.Time {
	if a == nil {
		return clock().UTC()
	}
	return a.at
}

func (a *agentWrite) checkVersion(before savings.State) error {
	if before.Version != a.guard.ExpectedVersion {
		return operationConflict("STALE_VERSION", "financial state has changed")
	}
	a.result.Before = before
	return nil
}

// The preview follows the full write path including receipt persistence.
// The result only leaves this package after rollback or commit succeeds.
func (a *agentWrite) finish(tx *sql.Tx, clock func() time.Time) error {
	if a == nil {
		return tx.Commit()
	}
	now := clock().UTC()
	if err := a.checkExpiry(now); err != nil {
		return err
	}
	if now.Before(a.at) || domain.DateFromTime(now) != domain.DateFromTime(a.at) {
		return operationConflict("STALE_VERSION", "financial date changed during execution")
	}
	if a.guard.Preview {
		return tx.Rollback()
	}
	return tx.Commit()
}
