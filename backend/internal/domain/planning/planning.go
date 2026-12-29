// Package planning compares temporary scenarios on one read-only ledger.
package planning

import (
	"context"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

type Snapshot struct {
	Ledger domain.FinancialSnapshot
	Now    time.Time
	Goals  []Goal
}

type Goal struct {
	ID              uuid.UUID
	Name            string
	Created         domain.CalendarDate
	Archived        bool
	Target, Monthly *int64
	Deadline        *domain.CalendarDate
}

type Purchase struct {
	Date   domain.CalendarDate
	Amount int64
	GoalID uuid.UUID
}

type Report struct {
	Today      string      `json:"today"`
	Through    string      `json:"through"`
	Free       *int64      `json:"free_kopecks,string"`
	Cash       *Cash       `json:"cash"`
	Goals      Goals       `json:"goals"`
	Simulation *Simulation `json:"simulation"`
}

func Calculate(ctx context.Context, s Snapshot, purchases []Purchase) (Report, error) {
	var result Report
	in := forecast.FromSnapshot(s.Ledger, s.Now)
	today := domain.DateFromTime(s.Now)
	through := today.AddDays(365)
	if through.Year > 9999 {
		through = domain.CalendarDate{Year: 9999, Month: 12, Day: 31}
	}
	result.Today, result.Through = today.String(), through.String()
	if err := validate(purchases, s.Goals, today, through); err != nil {
		return Report{}, err
	}

	// Only the evening balances are relevant. A one-day summary horizon
	// avoids extending the window to the profile's next income/custom date.
	in.RangeFrom, in.RangeTo = today, through
	in.Settings.HorizonPolicy = domain.HorizonCustomDate
	in.Settings.HorizonCustomDate = &today
	calendar, err := forecast.CalculateContext(ctx, in)
	if err != nil {
		return Report{}, err
	}
	balances, err := forecast.SavingsBalances(ctx, in)
	if err != nil {
		return Report{}, err
	}
	var base timeline
	if calendar.Summary != nil {
		result.Free = &calendar.Summary.CurrentBalance.Amount
		base = baseline(calendar, s.Ledger.Categories, *result.Free)
		result.Cash = new(base.summary())
	}
	result.Goals, err = compareGoals(ctx, s, balances, base, nil, through)
	if err != nil {
		return Report{}, err
	}
	if len(purchases) > 0 {
		result.Simulation, err = simulate(ctx, s, balances, calendar, base, purchases, through)
		if err != nil {
			return Report{}, err
		}
	}
	return result, nil
}

func validate(purchases []Purchase, goals []Goal, today, through domain.CalendarDate) error {
	if purchases != nil && (len(purchases) < 1 || len(purchases) > 20) {
		return domain.Validation("purchases", "expected 1 to 20 purchases")
	}
	for _, p := range purchases {
		if p.Amount < 1 || p.Amount > domain.MaxMoney {
			return domain.Validation("amount_kopecks", "expected a positive money amount")
		}
		if p.Date.Before(today) || p.Date.After(through) {
			return domain.Validation("date", "outside planning window")
		}
		if p.GoalID == uuid.Nil {
			continue
		}
		found := false
		for _, g := range goals {
			if g.ID == p.GoalID {
				if g.Archived {
					return savings.Conflict("GOAL_ARCHIVED", "restore the goal first")
				}
				found = true
				break
			}
		}
		if !found {
			return domain.ErrNotFound
		}
	}
	return nil
}
