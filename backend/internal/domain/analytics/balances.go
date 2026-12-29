package analytics

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
)

func balances(ctx context.Context, input forecast.Input, start time.Time) (Month, error) {
	row := Month{Month: start.Format("2006-01")}
	next := start.AddDate(0, 1, 0)
	if !input.AsOf.Before(next) {
		// EstimatedBalance closes yesterday at local midnight. Its ledger
		// cutoff is inclusive, so keep next month's first posting out.
		input.AsOf = next.UTC()
		input.Anchors = excludingMidnight(input.Anchors, next, func(a domain.BalanceAnchor) time.Time { return a.AnchoredAt })
		input.Transfers = excludingMidnight(input.Transfers, next, func(t domain.SavingsTransfer) time.Time { return t.EffectiveAt })
		input.Occurrences = excludingMidnight(input.Occurrences, next, posted)
		input.LegacyFacts = excludingMidnight(input.LegacyFacts, next, posted)
	}
	goals, err := forecast.SavingsBalances(ctx, input)
	if err != nil {
		return Month{}, err
	}
	// Goals may have opposite signs. A temporary subtotal in arbitrary
	// map order is not a ledger balance and can exceed the money bounds.
	var total big.Int
	for _, amount := range goals {
		total.Add(&total, big.NewInt(amount))
	}
	if !total.IsInt64() {
		return Month{}, domain.CalculationOverflow()
	}
	row.InGoals, err = domain.AddMoney(0, total.Int64())
	if err != nil {
		return Month{}, err
	}
	free, _, err := forecast.EstimatedBalance(ctx, input)
	if errors.Is(err, domain.ErrAnchorRequired) {
		return row, nil
	}
	if err != nil {
		return Month{}, err
	}
	capital, err := domain.AddMoney(row.InGoals, free.Amount)
	if err != nil {
		return Month{}, err
	}
	row.Capital = &capital
	return row, nil
}

func posted(o domain.EventOccurrence) time.Time {
	if o.EffectiveAt != nil {
		return *o.EffectiveAt
	}
	return time.Time{}
}

func excludingMidnight[T any](items []T, end time.Time, at func(T) time.Time) []T {
	// Forecast already ignores rows after AsOf. Avoid copying the ledger
	// unless a posting happens to land exactly on the boundary.
	var result []T
	for i, item := range items {
		if at(item).Equal(end) {
			if result == nil {
				result = make([]T, i, len(items)-1)
				copy(result, items[:i])
			}
		} else if result != nil {
			result = append(result, item)
		}
	}
	if result == nil {
		return items
	}
	return result
}
