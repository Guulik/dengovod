package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/google/uuid"
)

type cushionStore struct {
	repository.Store
	owner uuid.UUID
	reads int
	err   error
}

func (s *cushionStore) CushionSnapshot(ctx context.Context, owner, goalID uuid.UUID, clock func() time.Time) (domain.FinancialSnapshot, time.Time, error) {
	s.reads++
	if owner != s.owner {
		return domain.FinancialSnapshot{}, time.Time{}, domain.ErrNotFound
	}
	if ctx.Err() != nil {
		return domain.FinancialSnapshot{}, time.Time{}, ctx.Err()
	}
	return domain.FinancialSnapshot{Settings: domain.UserSettings{UserID: owner, BaseDayCost: domain.Rub(1)}}, clock(), s.err
}

func TestCalendarCushionUsesOneSnapshotAndClock(t *testing.T) {
	store := &cushionStore{owner: uuid.New()}
	app := New(store)
	ticks := 0
	app.Now = func() time.Time {
		ticks++
		return time.Date(2026, 7, 9, 20, 59, 58+ticks, 0, time.UTC)
	}
	q := forecast.CalendarCushionRequest{ReserveKopecks: 1, TargetDays: 7, Scenario: &forecast.CushionScenario{ReserveKopecks: new(int64(0))}}
	got, err := app.CalendarCushion(t.Context(), store.owner, q)
	if err != nil || store.reads != 1 || ticks != 1 || got.Today != "2026-07-09" || *got.Base.ShortfallDate != "2026-07-10" || *got.Scenario.ShortfallDate != "2026-07-09" {
		t.Fatalf("inconsistent snapshot: %+v, %v (reads %d ticks %d)", got, err, store.reads, ticks)
	}
	store.err = errors.New("snapshot unavailable")
	if got, err := app.CalendarCushion(t.Context(), store.owner, q); !errors.Is(err, store.err) || got.Today != "" || got.Scenario != nil {
		t.Fatalf("snapshot unavailable: %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := app.CalendarCushion(ctx, store.owner, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("context not propagated: %v", err)
	}
}
