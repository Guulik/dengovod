package forecast

import "github.com/alshatilov/dengovod/backend/internal/domain"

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

// ValidateDayTotalsChange compares an execution day's columns before checking
// history. A legacy sum can still exceed the limit after a partial repair.
// Only its unused budget (zero) is needed to replay that day's ledger.
func ValidateDayTotalsChange(before, after domain.DayProjection, prior, next *Input) (reserveChanged bool, err error) {
	var old, updated dayTotals
	for _, o := range before.Events {
		old.add(o)
	}
	for _, o := range after.Events {
		updated.add(o)
	}
	if err := updated.check(old); err != nil {
		return false, err
	}
	if old.marked.err != nil && updated.marked.err != nil {
		prior.exhaustedBudgetDay = before.Date
		next.exhaustedBudgetDay = after.Date
	}
	return old.marked.reserve(before.DayCost) != updated.marked.reserve(after.DayCost), nil
}
