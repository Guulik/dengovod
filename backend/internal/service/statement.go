package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/statement"
	"github.com/google/uuid"
)

// PreviewStatement never invokes a writer. The normal create command checks
// the same dataset again in its write transaction.
func (a *App) PreviewStatement(ctx context.Context, owner uuid.UUID, text string) (statement.Result, error) {
	id, err := a.store.DatasetID(ctx)
	if err != nil {
		return statement.Result{}, err
	}
	snapshot, err := a.store.FinancialSnapshot(ctx, owner)
	if err != nil {
		return statement.Result{}, err
	}
	current, err := a.store.DatasetID(ctx)
	if err != nil {
		return statement.Result{}, err
	}
	if current != id || id == uuid.Nil {
		return statement.Result{}, &domain.DomainError{Code: "DATASET_CHANGED", Message: "Набор данных изменился. Повторите предпросмотр.", Err: domain.ErrConflict}
	}
	return statement.Preview(ctx, text, owner, id, snapshot, a.Now())
}
