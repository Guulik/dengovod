package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/goalplan"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/google/uuid"
)

func (a *App) GoalSavingsPlan(ctx context.Context, owner, goal uuid.UUID) (repository.GoalPlanSnapshot, goalplan.Result, error) {
	plan, err := a.store.GoalSavingsPlan(ctx, owner, goal, a.Now)
	if err != nil {
		return plan, goalplan.Result{}, err
	}
	result, err := goalplan.Calculate(plan.Input)
	return plan, result, err
}

func (a *App) SetGoalSavingsPlan(ctx context.Context, owner uuid.UUID, c domain.GoalPlanChange) (int64, error) {
	return a.store.SetGoalSavingsPlan(ctx, owner, c, a.Now)
}
