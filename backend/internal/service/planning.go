package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain/planning"
	"github.com/google/uuid"
)

func (a *App) Planning(ctx context.Context, owner uuid.UUID, purchases []planning.Purchase) (planning.Report, error) {
	snapshot, err := a.store.PlanningSnapshot(ctx, owner, a.Now)
	if err != nil {
		return planning.Report{}, err
	}
	return planning.Calculate(ctx, snapshot, purchases)
}
