package repository

import (
	"context"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/play"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

type PlayRepository interface {
	PlayState(context.Context, uuid.UUID, rules.Flags, func() time.Time) (play.State, error)
	ApplyPlay(context.Context, uuid.UUID, play.Command, rules.Flags, func() time.Time) (string, error)
}
