package forecast

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// PlanningReserve is the part of a day's cost not already covered by posted expenses.
func PlanningReserve(day domain.DayProjection) int64 {
	var totals dayTotals
	for _, o := range day.Events {
		totals.add(o)
	}
	return totals.marked.reserve(day.DayCost)
}

// PlanningRunway reuses the cushion's cumulative costs and first shortfall rule.
// Only the scenario's costs include the hypothetical purchases.
func PlanningRunway(ctx context.Context, calendar Output, id uuid.UUID, balance int64, purchases []CushionPurchase) (int, int, error) {
	costs, err := cushionCosts(ctx, calendar, id)
	if err != nil {
		return 0, 0, err
	}
	before := cushionRunway(costs, nil, len(costs), balance, nil)
	for i := range costs {
		for _, p := range purchases {
			costs[i].required.Add(&costs[i].required, costs[i].purchase(&p))
		}
	}
	after := cushionRunway(costs, nil, len(costs), balance, nil)
	return before.FullDays, after.FullDays, nil
}
