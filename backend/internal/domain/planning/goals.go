package planning

import (
	"context"
	"math"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/goalplan"
	"github.com/google/uuid"
)

type Goals struct {
	Items    []GoalItem `json:"items"`
	Required int64      `json:"required_kopecks,string"`
	FirstGap *Gap       `json:"first_gap"`
	Complete bool       `json:"complete"`
}

type GoalItem struct {
	ID            uuid.UUID `json:"goal_id"`
	Name          string    `json:"name"`
	Balance       int64     `json:"balance_kopecks,string"`
	Target        *int64    `json:"target_kopecks,string"`
	Deadline      *string   `json:"deadline"`
	Monthly       *int64    `json:"monthly_kopecks,string"`
	Required      *int64    `json:"required_kopecks,string"`
	Remaining     *int64    `json:"remaining_kopecks,string"`
	Contributions *int      `json:"contributions"`
	Status        string    `json:"status"`
}

func compareGoals(ctx context.Context, s Snapshot, balances map[uuid.UUID]int64, line timeline, purchases []Purchase, through domain.CalendarDate) (Goals, error) {
	today := domain.DateFromTime(s.Now)
	out := Goals{Items: []GoalItem{}, Complete: len(line) > 0}
	outflows := make(map[string][]Cause)
	for _, g := range s.Goals {
		if err := ctx.Err(); err != nil {
			return Goals{}, err
		}
		if g.Archived {
			continue
		}
		balance := balances[g.ID]
		for _, p := range purchases {
			if p.GoalID == g.ID && (g.Deadline == nil || !p.Date.After(*g.Deadline)) {
				var err error
				balance, err = domain.AddMoney(balance, -p.Amount)
				if err != nil {
					return Goals{}, err
				}
			}
		}
		result, err := goalplan.Calculate(goalplan.Input{Created: g.Created, Today: today, Balance: balance, Target: g.Target, Monthly: g.Monthly, Deadline: g.Deadline})
		if err != nil {
			return Goals{}, err
		}
		item := GoalItem{ID: g.ID, Name: g.Name, Balance: balance, Target: g.Target, Monthly: g.Monthly}
		if g.Deadline != nil {
			item.Deadline = new(g.Deadline.String())
			if g.Deadline.After(through) {
				out.Complete = false
			}
		}
		switch {
		case g.Target == nil:
			item.Status = "missing_target"
			out.Complete = false
		case g.Deadline == nil:
			item.Remaining = new(max(0, *g.Target-balance))
			if *item.Remaining == 0 {
				item.Status = "reached"
				item.Required = new(int64)
			} else {
				item.Status = "missing_deadline"
				out.Complete = false
			}
		default:
			e := result.FromToday
			item.Status, item.Remaining, item.Required, item.Contributions = e.Status, &e.Remaining, e.Monthly, &e.Contributions
			if e.Monthly != nil {
				if *e.Monthly > math.MaxInt64-out.Required {
					return Goals{}, domain.CalculationOverflow()
				}
				out.Required += *e.Monthly
			}
			if e.Status == "overdue" {
				out.Complete = false
			}
			schedule(outflows, g, e, through)
		}
		out.Items = append(out.Items, item)
	}
	combined, err := line.with(outflows)
	if err != nil {
		return Goals{}, err
	}
	out.FirstGap = combined.gap()
	return out, nil
}

// Count dates with goalplan, then materialize only the contributions inside
// the visible window, always clamping the original day of the month.
func schedule(outflows map[string][]Cause, g Goal, e *goalplan.Estimate, through domain.CalendarDate) {
	left := e.Remaining
	for n := 1; left > 0; n++ {
		date := *g.Deadline
		amount := left
		if e.Monthly != nil {
			if n > e.Contributions {
				return
			}
			start := e.StartDate
			last := time.Date(start.Year, time.Month(start.Month)+time.Month(n)+1, 0, 0, 0, 0, 0, domain.Moscow)
			date = domain.DateFromTime(last)
			date.Day = min(start.Day, date.Day)
			amount = min(left, *e.Monthly)
		} else if date.Before(e.StartDate) {
			date = e.StartDate
		}
		if date.After(through) {
			return
		}
		outflows[date.String()] = append(outflows[date.String()], Cause{date.String(), "contribution", g.Name, amount})
		left -= amount
	}
}
