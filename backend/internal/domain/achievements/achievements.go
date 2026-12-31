// Package achievements derives historical awards from completed allocations.
// Current balances and subsequent edits do not change previously earned badges.
package achievements

import (
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Badge struct {
	GoalID   uuid.UUID
	Kind     string
	EarnedAt time.Time
}

type Deposit struct {
	GoalID                uuid.UUID
	Before, After, Target int64
	At                    time.Time
}

// Collection consumes deposits in commit order, then line order within a batch.
// A clock change must not reorder the first and fifth completed goals.
type Collection struct {
	earned    []Badge
	seen      map[uuid.UUID][3]bool
	completed int
}

func (c *Collection) Badges() []Badge {
	return append([]Badge{}, c.earned...)
}

func (c *Collection) Add(d Deposit) error {
	if d.GoalID == uuid.Nil || d.Before < -domain.MaxMoney || d.After > domain.MaxMoney ||
		d.Before >= d.After || d.Target < 1 || d.Target > domain.MaxMoney {
		return errors.New("invalid historical goal deposit")
	}
	if c.seen == nil {
		c.seen = make(map[uuid.UUID][3]bool)
	}
	award := func(kind string) {
		c.earned = append(c.earned, Badge{GoalID: d.GoalID, Kind: kind, EarnedAt: d.At.In(domain.Moscow)})
	}
	seen := c.seen[d.GoalID]
	for i, level := range [...]struct {
		percent int64
		kind    string
	}{{25, "quarter"}, {50, "half"}, {100, "complete"}} {
		// 100 * MaxMoney fits in int64. Compare before division so a
		// fractional kopeck cannot cause an early award.
		threshold := level.percent * d.Target
		if seen[i] || 100*d.Before >= threshold || 100*d.After < threshold {
			continue
		}
		seen[i] = true
		award(level.kind)
		if level.percent == 100 {
			c.completed++
			switch c.completed {
			case 1:
				award("first")
			case 5:
				award("five")
			}
		}
	}
	c.seen[d.GoalID] = seen
	return nil
}
