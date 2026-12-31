// Package goalplan estimates savings without scheduling or posting transfers.
package goalplan

import (
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
)

type Input struct {
	Created, Today  domain.CalendarDate
	Balance         int64
	Target, Monthly *int64
	Deadline        *domain.CalendarDate
}

type Result struct {
	Projections             []Projection
	FromCreation, FromToday *Estimate
}

type Projection struct {
	Months int
	Amount int64
}

type Estimate struct {
	StartDate     domain.CalendarDate
	Contributions int // Available dates, even if fewer payments would suffice.
	Remaining     int64
	Monthly       *int64
	Status        string
}

// Calculate uses kopecks. With validated inputs, projections are bounded by
// 25 * MaxMoney and remaining amounts by 2 * MaxMoney, both safe in int64.
func Calculate(input Input) (Result, error) {
	if err := input.validate(); err != nil {
		return Result{}, err
	}

	result := Result{Projections: []Projection{}}
	if input.Monthly != nil {
		for _, months := range []int{6, 12, 24} {
			result.Projections = append(result.Projections, Projection{
				Months: months,
				Amount: input.Balance + *input.Monthly*int64(months),
			})
		}
	}
	if input.Target != nil && input.Deadline != nil {
		target := progress.Target{Amount: input.Target}
		current := target.Status(input.Balance)
		result.FromCreation = estimate(input.Created, *input.Deadline, *input.Target)
		result.FromToday = estimate(input.Today, *input.Deadline, *current.Remaining)
	}
	return result, nil
}

func (input Input) validate() error {
	if _, err := domain.ParseDate(input.Created.String()); err != nil {
		return domain.Validation("created_date", "must be a valid calendar date")
	}
	if _, err := domain.ParseDate(input.Today.String()); err != nil || input.Today.Before(input.Created) {
		return domain.Validation("today", "must be a valid date on or after creation")
	}
	if input.Deadline != nil {
		if _, err := domain.ParseDate(input.Deadline.String()); err != nil || input.Deadline.Before(input.Created) {
			return domain.Validation("deadline", "must be a valid date on or after creation")
		}
	}
	if input.Balance < -domain.MaxMoney || input.Balance > domain.MaxMoney {
		return domain.Validation("balance_kopecks", "must be a valid money amount")
	}
	if input.Target != nil && (*input.Target < 1 || *input.Target > domain.MaxMoney) {
		return domain.Validation("target_kopecks", "must be a positive money amount or null")
	}
	if input.Monthly != nil && (*input.Monthly < 1 || *input.Monthly > domain.MaxMoney) {
		return domain.Validation("monthly_kopecks", "must be a positive money amount or null")
	}
	return nil
}

func estimate(start, deadline domain.CalendarDate, remaining int64) *Estimate {
	result := &Estimate{
		StartDate:     start,
		Contributions: contributionCount(start, deadline),
		Remaining:     remaining,
	}
	switch {
	case remaining == 0:
		result.Status = "reached"
		result.Monthly = new(int64)
	case deadline.Before(start):
		result.Status = "overdue"
	case deadline == start:
		result.Status = "due_today"
	case result.Contributions == 0:
		result.Status = "lump_sum"
	default:
		result.Status = "monthly"
		count := int64(result.Contributions)
		monthly := remaining / count
		if remaining%count != 0 {
			monthly++
		}
		result.Monthly = &monthly
	}
	return result
}

func contributionCount(start, deadline domain.CalendarDate) int {
	months := 12*(deadline.Year-start.Year) + deadline.Month - start.Month
	if months <= 0 {
		return 0
	}
	// Only the deadline month can be partial. Clamp the original day once
	// so a short February never shifts the March contribution.
	lastDay := time.Date(deadline.Year, time.Month(deadline.Month)+1, 0, 0, 0, 0, 0, domain.Moscow).Day()
	if deadline.Day < min(start.Day, lastDay) {
		months--
	}
	return months
}
