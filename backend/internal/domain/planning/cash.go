package planning

import (
	"math"
	"slices"
	"strings"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

type Day struct {
	Date    string `json:"date"`
	Balance int64  `json:"balance_kopecks,string"`
}

type Cause struct {
	Date   string `json:"date"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Amount int64  `json:"amount_kopecks,string"`
}

type Gap struct {
	Date      string  `json:"date"`
	Shortfall int64   `json:"shortfall_kopecks,string"`
	Recovery  *string `json:"recovery_date"`
	Causes    []Cause `json:"causes"`
}

type Cash struct {
	Days     []Day  `json:"days"`
	FirstGap *Gap   `json:"first_gap"`
	Minimum  *Day   `json:"minimum"`
	End      *int64 `json:"end_kopecks,string"`
	Daily    *int64 `json:"daily_kopecks,string"`
}

type point struct {
	Day
	causes []Cause
}

type timeline []point

// The calendar already includes facts, reconciliations and carried plans.
// Collect explanations only; do not post these amounts a second time.
func baseline(calendar forecast.Output, categories []domain.Category, free int64) timeline {
	names := make(map[uuid.UUID]string, len(categories))
	for _, c := range categories {
		names[c.ID] = strings.TrimSpace(c.Name)
	}
	line := make(timeline, len(calendar.Days))
	for i, d := range calendar.Days {
		p := &line[i]
		p.Day = Day{d.Date.String(), d.ExpectedBalance.Amount}
		groups := [][]domain.EventOccurrence{d.Events}
		if i == 0 {
			if free < 0 {
				p.causes = append(p.causes, Cause{p.Date, "opening", "Начальный дефицит", -free})
			}
			groups = append(groups, calendar.OngoingRanges)
		}
		for _, events := range groups {
			for _, o := range events {
				if o.Status != domain.OccurrencePlanned || o.PlannedGoalID != uuid.Nil {
					continue
				}
				kind, fallback := "required", "Обязательный расход"
				if o.Kind == domain.EventKindIncome {
					kind, fallback = "income", "Доход"
				} else if o.Necessity == domain.NecessityOptional {
					kind, fallback = "optional", "Необязательный расход"
				}
				name := strings.TrimSpace(o.Comment)
				if name == "" && o.CategoryID != nil {
					name = names[*o.CategoryID]
				}
				if name == "" {
					name = fallback
				}
				p.causes = append(p.causes, Cause{p.Date, kind, name, o.Amount.Amount})
			}
		}
		if reserve := forecast.PlanningReserve(d); reserve > 0 {
			p.causes = append(p.causes, Cause{p.Date, "reserve", "Остаток стоимости дня", reserve})
		}
	}
	return line
}

// Deduct each hypothetical outflow once, carrying the difference forward.
// Estimates may exceed MaxMoney, but must fit in signed kopecks (including the deficit).
func (line timeline) with(outflows map[string][]Cause) (timeline, error) {
	next := slices.Clone(line)
	var spent int64
	for i := range next {
		p := &next[i]
		extra := outflows[p.Date]
		for _, c := range extra {
			if c.Amount > math.MaxInt64-spent {
				return nil, domain.CalculationOverflow()
			}
			spent += c.Amount
		}
		if p.Balance < spent-math.MaxInt64 {
			return nil, domain.CalculationOverflow()
		}
		p.Balance -= spent
		p.causes = append(slices.Clip(p.causes), extra...)
	}
	return next, nil
}

func (line timeline) gap() *Gap {
	var gap *Gap
	for _, p := range line {
		if gap == nil {
			if p.Balance >= 0 {
				continue
			}
			gap = &Gap{Date: p.Date, Shortfall: -p.Balance, Causes: []Cause{}}
		}
		if p.Balance >= 0 {
			gap.Recovery = &p.Date
			break
		}
		gap.Causes = append(gap.Causes, p.causes...)
	}
	return gap
}

func (line timeline) summary() Cash {
	out := Cash{Days: make([]Day, 0, len(line)), FirstGap: line.gap()}
	if len(line) == 0 {
		return out
	}
	lowest, daily := line[0].Day, line[0].Balance
	for i, p := range line {
		out.Days = append(out.Days, p.Day)
		if p.Balance < lowest.Balance {
			lowest = p.Day
		}
		// Every evening must cover that many days of extra spending.
		daily = min(daily, p.Balance/int64(i+1))
	}
	out.Minimum = &lowest
	out.End = &line[len(line)-1].Balance
	out.Daily = new(max(0, daily))
	return out
}
