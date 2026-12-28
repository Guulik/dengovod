package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func (a *App) CalendarCushion(ctx context.Context, userID uuid.UUID, request forecast.CalendarCushionRequest) (forecast.CalendarCushionResult, error) {
	snapshot, err := a.store.FinancialSnapshot(ctx, userID)
	if err != nil {
		return forecast.CalendarCushionResult{}, err
	}
	return forecast.CalculateCalendarCushion(ctx, snapshot, a.Now(), request)
}
