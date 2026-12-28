// Package progress describes today's goal status. It never posts money.
package progress

import (
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Change struct {
	ID, GoalID uuid.UUID
	Expected   int64
	Target     *int64 // nil removes the target
}

func (c Change) Validate() error {
	if c.ID == uuid.Nil || c.GoalID == uuid.Nil || c.Expected < 0 {
		return domain.Validation("", "invalid identifiers or version")
	}
	if c.Target != nil && (*c.Target < 1 || *c.Target > domain.MaxMoney) {
		return domain.Validation("target_kopecks", "must be a positive money amount or null")
	}
	return nil
}

type Target struct {
	Sequence int64
	Amount   *int64
}
type Status struct {
	Target
	Remaining *int64
	Percent   *int64
	Reached   bool
}

// Both inputs are bounded by MaxMoney (2^53-1). Even 100*target
// and the distance from a negative balance fit safely in int64.
func (t Target) Status(balance int64) Status {
	s := Status{Target: t}
	if t.Amount == nil {
		return s
	}
	amount := *t.Amount
	remaining := max(0, amount-balance)
	percent := 100 * max(0, min(balance, amount)) / amount
	s.Remaining, s.Percent, s.Reached = &remaining, &percent, balance >= amount
	return s
}
