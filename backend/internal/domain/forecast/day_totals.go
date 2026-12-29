package forecast

import (
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// Track the four sums independently. An old overflow in one column must
// neither mask a new one in another nor prevent a repair in several steps.
type daySum struct {
	amount int64
	err    error
}

func (s *daySum) add(amount int64) {
	if s.err == nil {
		s.amount, s.err = domain.AddMoney(s.amount, amount)
	}
}

type dayTotals struct {
	income, required, optional, marked daySum
}

func (t *dayTotals) add(o domain.EventOccurrence) {
	if o.Status == domain.OccurrenceCancelled {
		return
	}
	if o.Kind != domain.EventKindExpense {
		t.income.add(o.Amount.Amount)
		return
	}
	if o.Necessity == domain.NecessityOptional {
		t.optional.add(o.Amount.Amount)
	} else {
		t.required.add(o.Amount.Amount)
	}
	if o.Status == domain.OccurrenceConfirmed && o.CountsTowardDayBudget {
		t.marked.add(o.Amount.Amount)
	}
}

func (t dayTotals) check(previous dayTotals) error {
	for _, pair := range [][2]daySum{{t.income, previous.income}, {t.required, previous.required}, {t.optional, previous.optional}, {t.marked, previous.marked}} {
		if pair[0].err != nil && pair[1].err == nil {
			return pair[0].err
		}
	}
	return nil
}

func (marked daySum) reserve(cost domain.Money) int64 {
	// All marked amounts are positive. Even an unrepresentable sum
	// necessarily exhausts the budget of a legacy day.
	if marked.err != nil {
		return 0
	}
	return max(0, cost.Amount-marked.amount)
}

// ValidateDayTotalsChange compares each column independently of the forecast.
// Only a change in unused budget can affect a later intraday reconciliation.
func ValidateDayTotalsChange(before, after domain.DayProjection) (reserveChanged bool, err error) {
	var old, next dayTotals
	for _, o := range before.Events {
		old.add(o)
	}
	for _, o := range after.Events {
		next.add(o)
	}
	return old.marked.reserve(before.DayCost) != next.marked.reserve(after.DayCost), next.check(old)
}

// Only open plans charged to free funds enter the forward projection.
func (t *dayTotals) addFreePlan(o domain.EventOccurrence) {
	if o.Status == domain.OccurrencePlanned && o.PlannedGoalID == uuid.Nil {
		t.add(o)
	}
}

// ValidateCurrentPlanTotalsChange compares two single-day OperationDays
// views for today. A pre-existing overflow in another column must not mask
// a new overflow when a range and today's plans are charged together.
func ValidateCurrentPlanTotalsChange(before, after Output) error {
	if len(before.Days) != 1 || len(after.Days) != 1 || before.Days[0].Date != after.Days[0].Date {
		return domain.Validation("range", "expected the same single day for both calendars")
	}
	plans := func(out Output) dayTotals {
		var totals dayTotals
		for _, events := range [][]domain.EventOccurrence{out.Days[0].Events, out.OngoingRanges} {
			for _, o := range events {
				totals.addFreePlan(o)
			}
		}
		return totals
	}
	return plans(after).check(plans(before))
}
