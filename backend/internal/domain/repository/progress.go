package repository

import (
	"context"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
	"time"
)

type ProgressRepository interface {
	ProgressSnapshot(context.Context, uuid.UUID, func() time.Time) (savings.State, map[uuid.UUID]progress.Target, error)
	SetGoalTarget(context.Context, uuid.UUID, progress.Change, func() time.Time) (int64, error)
}
