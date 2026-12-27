package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
)

// Validate the same projections served to the user, not a second set of
// financial formulas. A single-day query spans the ordinary forecast horizon
// and crosses invisible history sparsely. Never expand a whole old series.
func validateOperationChange(ctx context.Context, tx *sql.Tx, before, after domain.FinancialSnapshot, cmd domain.OperationCommand, current domain.EventOccurrence, now time.Time) error {
	today := domain.DateFromTime(now)
	dates := []domain.CalendarDate{today}
	if current.Status != "" && !current.PlanMissing {
		dates = append(dates, current.PlanDate())
	}
	if cmd.Plan != nil {
		dates = append(dates, cmd.Plan.Date)
	}
	if cmd.Fact != nil || current.Status == domain.OccurrenceConfirmed {
		if err := validateOperationBalance(ctx, tx, after, now, cmd.Fact, current); err != nil {
			return err
		}
		at := current.EffectiveAt
		if cmd.Fact != nil {
			at = &cmd.Fact.EffectiveAt
		}
		dates = append(dates, domain.DateFromTime(*at))
		// NEXT_INCOME may exclude today, and planned income can mask a
		// shortfall. Check the close of today using posted money alone.
		if err := guardNewOverflow(before, after, func(s domain.FinancialSnapshot) error {
			_, _, err := forecast.EstimatedBalance(ctx, forecast.FromSnapshot(s, today.AddDays(1).Time()))
			if errors.Is(err, domain.ErrAnchorRequired) {
				return nil
			}
			return err
		}); err != nil {
			return err
		}
	}
	seen := make(map[domain.CalendarDate]bool)
	for _, date := range dates {
		if seen[date] || domain.DaysBetween(today, date) > forecast.MaxForecastDays {
			continue
		}
		seen[date] = true
		if err := guardNewOverflow(before, after, func(s domain.FinancialSnapshot) error {
			in := forecast.FromSnapshot(s, now)
			in.RangeFrom, in.RangeTo = date, date
			_, err := forecast.CalculateContext(ctx, in)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// A broken old forecast must remain repairable in several commands. Only
// recompute the original result when the updated projection overflows.
func guardNewOverflow(before, after domain.FinancialSnapshot, check func(domain.FinancialSnapshot) error) error {
	err := check(after)
	var problem *domain.DomainError
	if !errors.As(err, &problem) || problem.Code != "CALCULATION_OVERFLOW" {
		return err
	}
	prior := check(before)
	if errors.As(prior, &problem) && problem.Code == "CALCULATION_OVERFLOW" {
		return nil
	}
	if prior != nil {
		return prior
	}
	return err
}

// A new posting follows every anchor at that instant. A removed posting keeps
// its original position even if a later reconciliation has the same timestamp.
func validateOperationBalance(ctx context.Context, tx *sql.Tx, after domain.FinancialSnapshot, now time.Time, added *domain.OperationFact, removed domain.EventOccurrence) error {
	through := latestPosting(after, now)
	if removed.EffectiveAt != nil && removed.EffectiveAt.After(through) {
		through = *removed.EffectiveAt
	}
	if !after.HasSavingsGoals && len(after.Transfers) == 0 && len(after.Anchors) > 0 {
		// An old reserve can overflow before a later reconciliation. Preserve the
		// raw ledger checks, but only replay estimates from the affected segment.
		if err := validateLedger(ctx, tx, after.Settings.UserID); err != nil {
			return err
		}
		at, marked := removed.EffectiveAt, removed.CountsTowardDayBudget
		if added != nil {
			at, marked = &added.EffectiveAt, added.CountsTowardDayBudget
		}
		var previous *domain.BalanceAnchor
		var anchors []domain.BalanceAnchor
		for _, a := range after.Anchors {
			before := a.AnchoredAt.Before(*at) || a.AnchoredAt.Equal(*at) && (added != nil || a.Sequence < removed.Sequence)
			if !before {
				// A reconciliation ends the changed segment. A marked expense
				// still affects the reserve after a reset on the same Moscow day.
				if (!marked || domain.DateFromTime(a.AnchoredAt) != domain.DateFromTime(*at)) && a.AnchoredAt.Before(through) {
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
		after.Anchors = anchors
	}
	_, err := forecast.SavingsBalances(ctx, forecast.FromSnapshot(after, through))
	return err
}
