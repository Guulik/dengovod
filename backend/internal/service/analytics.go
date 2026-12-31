package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain/analytics"
	"github.com/google/uuid"
)

func (a *App) Analytics(ctx context.Context, owner uuid.UUID, month string) (analytics.Report, error) {
	snapshot, now, err := a.store.CushionSnapshot(ctx, owner, uuid.Nil, a.Now)
	if err != nil {
		return analytics.Report{}, err
	}
	return analytics.Calculate(ctx, snapshot, now, month)
}
