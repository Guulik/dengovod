package service

import (
	"context"
	"errors"
	"strings"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

type SavingsSummary struct {
	savings.State
	Forecasts map[uuid.UUID]int64
}

func (a *App) SavingsSummary(ctx context.Context, owner uuid.UUID) (SavingsSummary, error) {
	state, err := a.store.SavingsState(ctx, owner, a.Now)
	if err != nil {
		return SavingsSummary{}, err
	}
	forecasts := make(map[uuid.UUID]int64, len(state.Goals))
	for id, goal := range state.Goals {
		if err := ctx.Err(); err != nil {
			return SavingsSummary{}, err
		}
		if goal.Archived {
			continue
		}
		value, _, err := state.ForecastGoal(id, state.HorizonDate, nil, 0)
		if err != nil {
			// A broken forecast must not hide the balance or prevent repairs.
			var problem *domain.DomainError
			if errors.As(err, &problem) && problem.Code == "CALCULATION_OVERFLOW" {
				continue
			}
			return SavingsSummary{}, err
		}
		forecasts[id] = value
	}
	return SavingsSummary{state, forecasts}, nil
}

func (a *App) ApplySavings(ctx context.Context, owner uuid.UUID, cmd savings.Command) (savings.Receipt, error) {
	return a.store.ApplySavings(ctx, owner, cmd, a.Now)
}

type SavingsPreview struct {
	ExpectedVersion string
	GoalID          uuid.UUID
	Date            domain.CalendarDate
	Amount          int64
	Necessity       domain.EventNecessity
	Exclude         *domain.OperationKey
}

func (a *App) PreviewSavings(ctx context.Context, owner uuid.UUID, request SavingsPreview) (int64, []domain.EventOccurrence, error) {
	if strings.TrimSpace(request.ExpectedVersion) == "" {
		return 0, nil, domain.Validation("expected_version", "a version is required")
	}
	if request.Amount < 1 || request.Amount > domain.MaxMoney {
		return 0, nil, domain.Validation("amount", "must be positive and within the supported money range")
	}
	var extra int64
	switch request.Necessity {
	case domain.NecessityRequired:
		extra = request.Amount
	case domain.NecessityOptional:
	default:
		return 0, nil, domain.Validation("necessity", "expected REQUIRED or OPTIONAL")
	}
	state, err := a.store.SavingsState(ctx, owner, a.Now)
	if err != nil {
		return 0, nil, err
	}
	if state.Version != request.ExpectedVersion {
		return 0, nil, savings.Conflict("STALE_VERSION", "financial state has changed")
	}
	return state.ForecastGoal(request.GoalID, request.Date, request.Exclude, extra)
}
