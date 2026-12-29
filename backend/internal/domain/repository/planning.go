package repository

import (
	"context"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/planning"
	"github.com/google/uuid"
)

type PlanningRepository interface {
	PlanningSnapshot(context.Context, uuid.UUID, func() time.Time) (planning.Snapshot, error)
}
