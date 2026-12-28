package service

import (
	"context"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/google/uuid"
)

type GoalProgress struct {
	ID uuid.UUID
	progress.Status
}

func (a *App) GoalProgress(ctx context.Context, owner uuid.UUID) (string, []GoalProgress, error) {
	state, targets, err := a.store.ProgressSnapshot(ctx, owner, a.Now)
	if err != nil {
		return "", nil, err
	}
	out := make([]GoalProgress, 0, len(state.GoalsInfo))
	for _, g := range state.GoalsInfo {
		out = append(out, GoalProgress{g.ID, targets[g.ID].Status(state.Goals[g.ID].Balance)})
	}
	return state.Version, out, nil
}
func (a *App) SetGoalTarget(ctx context.Context, owner uuid.UUID, c progress.Change) (int64, error) {
	return a.store.SetGoalTarget(ctx, owner, c, a.Now)
}
