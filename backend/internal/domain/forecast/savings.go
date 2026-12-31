package forecast

import (
	"context"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func validateGoalPurchase(o *domain.EventOccurrence) error {
	if o.Status != domain.OccurrenceConfirmed || o.EffectiveAt == nil || o.Kind != domain.EventKindExpense {
		return domain.Validation("funding_goal_id", "requires a confirmed expense with an execution time")
	}
	if o.CountsTowardDayBudget {
		return domain.Validation("counts_toward_day_budget", "a goal purchase cannot consume the free day budget")
	}
	if o.Amount.Amount <= 0 || o.Amount.Currency != "RUB" {
		return domain.Validation("amount", "goal purchase requires a positive amount in RUB")
	}
	if o.Amount.Amount > domain.MaxMoney {
		return domain.CalculationOverflow()
	}
	return nil
}

// SavingsBalances checks the posted ledger through AsOf and returns signed
// balances for goals touched by transfers or purchases. Historical corrections
// can change past balances without reapplying limits to old transfers.
func SavingsBalances(ctx context.Context, input Input) (map[uuid.UUID]int64, error) {
	ledger, err := points(ctx, input)
	if err != nil {
		return nil, err
	}
	today := domain.DateFromTime(input.AsOf)
	h := savingsHistory{goals: make(map[uuid.UUID]int64)}
	for _, p := range ledger {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		day := domain.DateFromTime(p.at)
		if !h.known && p.anchor != nil {
			h.periods, err = reservePeriods(ctx, input, day, today.AddDays(-1))
			if err != nil {
				return nil, err
			}
		}
		if err := h.closeDays(ctx, day); err != nil {
			return nil, err
		}
		if err := h.apply(p); err != nil {
			return nil, err
		}
	}
	if err := h.closeDays(ctx, today); err != nil {
		return nil, err
	}
	return h.goals, nil
}

type savingsHistory struct {
	periods                  reserveTimeline
	goals                    map[uuid.UUID]int64
	inGoals, actual, reserve int64
	known                    bool
}

// Between ledger points the reserve can only increase. Check its final
// effect before any point (including a midnight anchor) can mask it.
func (h *savingsHistory) closeDays(ctx context.Context, until domain.CalendarDate) error {
	if !h.known {
		return nil
	}
	reserve, err := h.periods.accrue(ctx, h.reserve, until)
	if err != nil || reserve == h.reserve {
		return err
	}
	h.reserve = reserve
	return h.checkEstimate()
}

func (h *savingsHistory) apply(p ledgerPoint) error {
	var err error
	if t := p.transfer; t != nil {
		if t.FromGoalID != uuid.Nil {
			h.goals[t.FromGoalID], err = domain.AddMoney(h.goals[t.FromGoalID], -t.Amount)
			if err != nil {
				return err
			}
		}
		if t.ToGoalID != uuid.Nil {
			h.goals[t.ToGoalID], err = domain.AddMoney(h.goals[t.ToGoalID], t.Amount)
			if err != nil {
				return err
			}
		}
		// A move between goals never changes their sum. Apply both sides
		// before checking capital, even at the money bounds.
		h.inGoals, err = domain.AddMoney(h.inGoals, -p.amount)
		if err != nil {
			return err
		}
	}
	if o := p.purchase; o != nil {
		// Purchases can precede the first reconciliation and leave a goal negative.
		id := o.FundingGoalID
		h.goals[id], err = domain.AddMoney(h.goals[id], -o.Amount.Amount)
		if err != nil {
			return err
		}
		h.inGoals, err = domain.AddMoney(h.inGoals, -o.Amount.Amount)
		if err != nil {
			return err
		}
	}
	if p.anchor != nil {
		h.known, h.actual, h.reserve = true, 0, 0
	}
	if !h.known {
		_, err := domain.AddMoney(0, p.amount)
		return err
	}
	h.actual, err = domain.AddMoney(h.actual, p.amount)
	if err != nil {
		return err
	}
	if _, err := domain.AddMoney(h.actual, h.inGoals); err != nil {
		return err
	}
	return h.checkEstimate()
}

func (h *savingsHistory) checkEstimate() error {
	estimated, err := domain.AddMoney(h.actual, -h.reserve)
	if err != nil {
		return err
	}
	_, err = domain.AddMoney(estimated, h.inGoals)
	return err
}
