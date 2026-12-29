package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
)

// Only project the changed dates. Even a single distant payment must not
// cause recurring plans to expand between today and that payment.
func validateOperationChange(ctx context.Context, tx *sql.Tx, before, after domain.FinancialSnapshot, cmd domain.OperationCommand, current domain.EventOccurrence, now time.Time) error {
	today := domain.DateFromTime(now)
	var dates []domain.CalendarDate
	addPlan := func(start domain.CalendarDate, end *domain.CalendarDate) {
		dates = append(dates, start)
		if end != nil && start.Before(today) && !end.Before(today) {
			dates = append(dates, today)
		}
	}
	if current.Status != "" && !current.PlanMissing {
		addPlan(current.PlanDate(), current.DateTo)
	}
	if cmd.Plan != nil {
		addPlan(cmd.Plan.Date, cmd.Plan.DateTo)
	}
	at := current.EffectiveAt
	if cmd.Fact != nil {
		at = &cmd.Fact.EffectiveAt
	}
	if at != nil {
		dates = append(dates, domain.DateFromTime(*at))
	}
	old, next := forecast.FromSnapshot(before, now), forecast.FromSnapshot(after, now)
	seen := make(map[domain.CalendarDate]bool)
	reserveChanged := false
	for _, date := range dates {
		if seen[date] || domain.DaysBetween(today, date) > forecast.MaxForecastDays {
			continue
		}
		seen[date] = true
		old.RangeFrom, old.RangeTo = date, date
		next.RangeFrom, next.RangeTo = date, date
		prior, err := forecast.OperationDays(ctx, old)
		if err != nil {
			return err
		}
		updated, err := forecast.OperationDays(ctx, next)
		if err != nil {
			return err
		}
		changed, err := forecast.ValidateDayTotalsChange(prior.Days[0], updated.Days[0])
		if err != nil {
			return err
		}
		if date == today && (len(prior.OngoingRanges) > 0 || len(updated.OngoingRanges) > 0) {
			if err := forecast.ValidateCurrentPlanTotalsChange(prior, updated); err != nil {
				return err
			}
		}
		reserveChanged = reserveChanged || changed
	}
	if at != nil {
		// Removing a mark cannot increase marked spending. A legacy sum may
		// still overflow, but the unused reserve is exactly zero in that case.
		if current.Status == domain.OccurrenceConfirmed && current.CountsTowardDayBudget && seen[domain.DateFromTime(*at)] {
			old.ReducingMarkedDay = domain.DateFromTime(*at)
			next.ReducingMarkedDay = old.ReducingMarkedDay
		}
		if err := validateOperationBalance(ctx, tx, after, next, *at, current.Sequence, reserveChanged); err != nil {
			return err
		}
		// NEXT_INCOME may exclude today, and planned income can mask a
		// shortfall. Check the close of today using posted money alone.
		closeDay := func(in forecast.Input) error {
			in.AsOf = today.AddDays(1).Time()
			_, _, err := forecast.EstimatedBalance(ctx, in)
			if errors.Is(err, domain.ErrAnchorRequired) {
				return nil
			}
			return err
		}
		if err := checkProjectionChange(old, next, closeDay); err != nil {
			return err
		}
		if after.HasSavingsGoals || len(after.Transfers) != 0 {
			if err := checkClosingCapitalChange(ctx, old, next); err != nil {
				return err
			}
		}
	}
	project := func(in forecast.Input) error {
		in.RangeFrom, in.RangeTo = today, today
		_, err := forecast.CalculateContext(ctx, in)
		return err
	}
	err := project(next)
	if err == nil {
		return nil
	}
	if err := compareProjectionError(old, err, project); err != nil {
		return err
	}
	// An existing error later in the horizon can hide a new overflow
	// tonight. Only this repair path needs a separate one-day projection.
	if seen[today] {
		return checkProjectionChange(old, next, func(in forecast.Input) error {
			in.Settings.HorizonPolicy, in.Settings.HorizonCustomDate = domain.HorizonCustomDate, &today
			return project(in)
		})
	}
	return nil
}

// A goal-funded purchase can leave free funds in range but make total
// capital overflow when today's unused day budget is deducted. Check the
// posted ledger through Moscow midnight, before a new anchor could reset it.
func validateClosingCapital(ctx context.Context, input forecast.Input) error {
	input.AsOf = domain.DateFromTime(input.AsOf).AddDays(1).Time()
	_, err := forecast.SavingsBalances(ctx, input)
	return err
}

func checkClosingCapitalChange(ctx context.Context, before, after forecast.Input) error {
	return checkProjectionChange(before, after, func(in forecast.Input) error {
		return validateClosingCapital(ctx, in)
	})
}

// Recompute the original projection only on failure. An existing overflow
// or occurrence cap can take more than one edit to repair.
func checkProjectionChange(before, after forecast.Input, check func(forecast.Input) error) error {
	return compareProjectionError(before, check(after), check)
}

func compareProjectionError(before forecast.Input, err error, check func(forecast.Input) error) error {
	var problem, prior *domain.DomainError
	if !errors.As(err, &problem) || !(problem.Code == "CALCULATION_OVERFLOW" || problem.Code == "VALIDATION_ERROR" && problem.Field == "range") {
		return err
	}
	previous := check(before)
	if errors.As(previous, &prior) && prior.Code == problem.Code && prior.Field == problem.Field {
		return nil
	}
	if previous != nil && prior == nil {
		return previous
	}
	return err
}

// A new posting follows every anchor at that instant. A removed posting keeps
// its original position even if a later reconciliation has the same timestamp.
func validateOperationBalance(ctx context.Context, tx *sql.Tx, after domain.FinancialSnapshot, input forecast.Input, at time.Time, removedSequence int64, reserveChanged bool) error {
	through := latestPosting(after, input.AsOf)
	if at.After(through) {
		through = at
	}
	if !after.HasSavingsGoals && len(after.Transfers) == 0 && len(after.Anchors) > 0 {
		// An old reserve can overflow in another reconciled segment.
		end := through
		var previous *domain.BalanceAnchor
		var anchors []domain.BalanceAnchor
		for _, a := range after.Anchors {
			before := a.AnchoredAt.Before(at) || a.AnchoredAt.Equal(at) && (removedSequence == 0 || a.Sequence < removedSequence)
			if !before {
				// A reconciliation ends the changed segment. A change in the
				// reserve survives a reset on the same Moscow day.
				if (!reserveChanged || domain.DateFromTime(a.AnchoredAt) != domain.DateFromTime(at)) && a.AnchoredAt.Before(through) {
					through = a.AnchoredAt
				}
				anchors = append(anchors, a)
			} else if previous == nil || a.AnchoredAt.After(previous.AnchoredAt) || a.AnchoredAt.Equal(previous.AnchoredAt) && a.Sequence > previous.Sequence {
				previous = &a
			}
		}
		if previous != nil {
			anchors = append(anchors, *previous)
		}
		// SavingsBalances already checks the raw ledger when no segment
		// was excluded. Only run a separate full check if we cut the history.
		if through.Before(end) || len(anchors) != len(after.Anchors) {
			if err := validateLedger(ctx, tx, after.Settings.UserID); err != nil {
				return err
			}
		}
		input.Anchors = anchors
	}
	input.AsOf = through
	_, err := forecast.SavingsBalances(ctx, input)
	return err
}
