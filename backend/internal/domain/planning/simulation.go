package planning

import (
	"context"
	"fmt"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

type Simulation struct {
	Cash
	SafeDate          *string  `json:"safe_date"`
	SafePurchaseIndex *int     `json:"safe_purchase_index"`
	Goals             Goals    `json:"goals"`
	Runways           []Runway `json:"runways"`
}

type Runway struct {
	GoalID uuid.UUID `json:"goal_id"`
	Before *int      `json:"before_days"`
	After  *int      `json:"after_days"`
}

func simulate(ctx context.Context, s Snapshot, balances map[uuid.UUID]int64, calendar forecast.Output, base timeline, purchases []Purchase, through domain.CalendarDate) (*Simulation, error) {
	free := make(map[string][]Cause)
	byGoal := make(map[uuid.UUID][]forecast.CushionPurchase)
	for i, p := range purchases {
		if p.GoalID != uuid.Nil {
			byGoal[p.GoalID] = append(byGoal[p.GoalID], forecast.CushionPurchase{Date: p.Date, AmountKopecks: p.Amount})
			continue
		}
		date := p.Date.String()
		free[date] = append(free[date], Cause{date, "purchase", fmt.Sprintf("Покупка №%d", i+1), p.Amount})
	}
	line, err := base.with(free)
	if err != nil {
		return nil, err
	}
	result := &Simulation{Cash: line.summary(), Runways: []Runway{}}
	result.SafeDate, result.SafePurchaseIndex = safeMove(line, purchases)
	result.Goals, err = compareGoals(ctx, s, balances, line, purchases, through)
	if err != nil {
		return nil, err
	}
	for _, g := range s.Goals {
		rows := byGoal[g.ID]
		if len(rows) == 0 {
			continue
		}
		r := Runway{GoalID: g.ID}
		if balances[g.ID] >= 0 && len(calendar.Days) == 366 {
			before, after, err := forecast.PlanningRunway(ctx, calendar, g.ID, balances[g.ID], rows)
			if err != nil {
				return nil, err
			}
			r.Before, r.After = &before, &after
		}
		result.Runways = append(result.Runways, r)
	}
	return result, nil
}

// Moving a single purchase raises only the evenings between its original
// and new dates. It must therefore cover every deficit and move past the
// last negative evening. Ties prefer the latest original date, then input.
func safeMove(line timeline, purchases []Purchase) (*string, *int) {
	first, last := -1, -1
	var needed int64
	for i, p := range line {
		if p.Balance < 0 {
			if first < 0 {
				first = i
			}
			last = i
			needed = max(needed, -p.Balance)
		}
	}
	if first < 0 || last+1 == len(line) {
		return nil, nil
	}
	best := -1
	for i, p := range purchases {
		if p.GoalID != uuid.Nil || p.Amount < needed || p.Date.String() > line[first].Date {
			continue
		}
		if best < 0 || !p.Date.Before(purchases[best].Date) {
			best = i
		}
	}
	if best < 0 {
		return nil, nil
	}
	return &line[last+1].Date, &best
}
