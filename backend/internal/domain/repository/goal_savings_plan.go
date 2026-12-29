package repository

import (
	"context"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/goalplan"
	"github.com/google/uuid"
)

type GoalPlanSnapshot struct {
	Version                  string
	Sequence, TargetSequence int64
	goalplan.Input
}

type GoalPlanRepository interface {
	GoalSavingsPlan(context.Context, uuid.UUID, uuid.UUID, func() time.Time) (GoalPlanSnapshot, error)
	SetGoalSavingsPlan(context.Context, uuid.UUID, domain.GoalPlanChange, func() time.Time) (int64, error)
}
