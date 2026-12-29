package service

import (
	"context"
	"github.com/google/uuid"
)

func (a *App) DatasetID(ctx context.Context) (uuid.UUID, error) { return a.store.DatasetID(ctx) }
