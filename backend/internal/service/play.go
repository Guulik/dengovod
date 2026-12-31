package service

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain/play"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

func (a *App) PlayState(ctx context.Context, owner uuid.UUID) (play.State, rules.Flags, error) {
	flags := a.rules.Snapshot()
	state, err := a.store.PlayState(ctx, owner, flags, a.Now)
	return state, flags, err
}

func (a *App) ApplyPlay(ctx context.Context, owner uuid.UUID, cmd play.Command) (string, error) {
	return a.store.ApplyPlay(ctx, owner, cmd, a.rules.Snapshot(), a.Now)
}
