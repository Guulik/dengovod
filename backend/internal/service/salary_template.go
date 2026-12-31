package service

import (
	"context"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func (a *App) SalaryTemplate(ctx context.Context, owner uuid.UUID) ([]savings.Line, error) {
	return a.store.SalaryTemplate(ctx, owner)
}
