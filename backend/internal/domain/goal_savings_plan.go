package domain

import "github.com/google/uuid"

type GoalPlanChange struct {
	ID, GoalID uuid.UUID
	Expected   int64
	Monthly    *int64
	Deadline   *string
}

func (c GoalPlanChange) Validate() error {
	if c.ID == uuid.Nil || c.GoalID == uuid.Nil || c.Expected < 0 {
		return Validation("", "invalid identifiers or version")
	}
	if c.Monthly != nil && (*c.Monthly < 1 || *c.Monthly > MaxMoney) {
		return Validation("monthly_kopecks", "expected a positive amount or null")
	}
	if c.Deadline != nil {
		if _, err := ParseDate(*c.Deadline); err != nil {
			return Validation("deadline", "expected YYYY-MM-DD or null")
		}
	}
	return nil
}
