package forecast

import (
	"context"
	"maps"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// OperationDays makes a bounded calendar window available even if calculating
// balances or adding up the day's events would overflow. There is no projection
// between today and the requested dates.
func OperationDays(ctx context.Context, input Input) (Output, error) {
	if err := ValidateCalendarRange(input.RangeFrom, input.RangeTo); err != nil {
		return Output{}, err
	}
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	index, states := indexOperations(input)
	plan, err := projectOperations(ctx, input, index, states, dateWindow{input.RangeFrom, input.RangeTo})
	if err != nil {
		return Output{}, err
	}
	ongoing, err := ongoingRanges(ctx, input, index, states, input.RangeFrom)
	if err != nil {
		return Output{}, err
	}
	out := Output{Revision: input.Revision, OngoingRanges: ongoing}
	for d := input.RangeFrom; !d.After(input.RangeTo); d = d.AddDays(1) {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		out.Days = append(out.Days, domain.DayProjection{
			Date: d, DayCost: dayCost(d, input), Events: plan[d.String()],
		})
	}
	return out, nil
}

// ValidateCalendarRange checks the inclusive window shared by both calendar views.
func ValidateCalendarRange(from, to domain.CalendarDate) error {
	if to.Before(from) {
		return domain.Validation("to", "must not precede from")
	}
	if domain.DaysBetween(from, to) >= 366 {
		return domain.Validation("to", "calendar range must not exceed 366 days")
	}
	return nil
}

func indexOperations(input Input) (domain.OperationIndex, map[domain.OperationKey]domain.OccurrenceStatus) {
	states := make(map[domain.OperationKey]domain.OccurrenceStatus, len(input.Occurrences))
	for _, o := range input.Occurrences {
		states[o.OperationKey()] = o.Status
	}
	return domain.NewOperationIndex(input.Events, input.OperationExceptions, maps.Keys(states)), states
}

// ongoingRanges finds open expenses that started before the boundary and
// still cover it. Only standalone events (including replacements) can have
// an end date. Looking up the original key avoids expanding earlier days.
func ongoingRanges(ctx context.Context, input Input, index domain.OperationIndex, states map[domain.OperationKey]domain.OccurrenceStatus, boundary domain.CalendarDate) ([]domain.EventOccurrence, error) {
	var ranges []domain.EventOccurrence
	for i := range input.Events {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		event := &input.Events[i]
		if event.DateTo == nil || event.DateTo.Before(boundary) || !event.Recurrence.StartDate.Before(boundary) {
			continue
		}
		o, active := index.ScheduledPlan(*event, event.Recurrence.StartDate)
		if !active || states[o.OperationKey()] != "" {
			continue
		}
		if len(ranges) == maxExpandedOccurrences {
			return nil, expansionLimitError()
		}
		o.PlannedGoalID = input.PlanGoalIDs[o.OperationKey()]
		ranges = append(ranges, o)
	}
	return ranges, nil
}

type dateWindow struct {
	from, to domain.CalendarDate
}

// Both views expand the same rules and match saved states by original key.
// A forecast can cover two disjoint windows, but scans the saved ledger once.
func projectOperations(ctx context.Context, input Input, index domain.OperationIndex, states map[domain.OperationKey]domain.OccurrenceStatus, windows ...dateWindow) (map[string][]domain.EventOccurrence, error) {
	var plan map[string][]domain.EventOccurrence
	for _, w := range windows {
		if w.to.Before(w.from) {
			continue
		}
		days, err := expand(ctx, input, index, w.from, w.to)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			plan = days
		} else {
			maps.Copy(plan, days)
		}
	}
	visible := func(date domain.CalendarDate) bool {
		for _, w := range windows {
			if !date.Before(w.from) && !date.After(w.to) {
				return true
			}
		}
		return false
	}
	for day, items := range plan {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		filtered := items[:0]
		for _, o := range items {
			key := o.OperationKey()
			if status, ok := states[key]; ok {
				if status != domain.OccurrenceCancelled {
					continue
				}
				o.Status = status
			}
			o.PlannedGoalID = input.PlanGoalIDs[key]
			filtered = append(filtered, o)
		}
		plan[day] = filtered
	}
	for _, list := range [][]domain.EventOccurrence{input.Occurrences, input.LegacyFacts} {
		for _, saved := range list {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var date domain.CalendarDate
			switch {
			case saved.Status == domain.OccurrenceConfirmed && saved.EffectiveAt != nil:
				if saved.EffectiveAt.After(input.AsOf) {
					continue
				}
				date = domain.DateFromTime(*saved.EffectiveAt)
			case saved.FundingGoalID != uuid.Nil:
				// A missing execution time or a non-posted source is invalid.
				// Use the plan date only to scope that error to the requested window.
				if saved.EffectiveAt != nil && saved.EffectiveAt.After(input.AsOf) {
					continue
				}
				date = index.ProjectSaved(saved).PlanDate()
			case saved.Status == domain.OccurrenceCancelled:
				if saved.SeriesDeleted {
					continue
				}
				// A cancellation with a plan appears on its scheduled day
				// above. Only a detached one can remain on the old date.
				date = saved.Date
			default:
				continue
			}
			if !visible(date) {
				continue
			}
			if saved.FundingGoalID != uuid.Nil {
				if err := validateGoalPurchase(&saved); err != nil {
					return nil, err
				}
			}
			o := index.ProjectSaved(saved)
			if !o.PlanMissing {
				o.PlannedGoalID = input.PlanGoalIDs[o.OperationKey()]
			}
			if o.Status == domain.OccurrenceCancelled && !o.PlanMissing {
				continue
			}
			plan[date.String()] = append(plan[date.String()], o)
		}
	}
	return plan, nil
}
