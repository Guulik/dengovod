package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func (a *App) CalendarCushion(ctx context.Context, userID uuid.UUID, request forecast.CalendarCushionRequest) (forecast.CalendarCushionResult, error) {
	snapshot, now, err := a.store.CushionSnapshot(ctx, userID, request.GoalID, a.Now)
	if err != nil {
		return forecast.CalendarCushionResult{}, err
	}
	return forecast.CalculateCalendarCushion(ctx, snapshot, now, request)
}
