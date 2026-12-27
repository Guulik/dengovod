package savings

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Kind string

const (
	KindCreate    Kind = "CREATE"
	KindAllocate  Kind = "ALLOCATE"
	KindReturn    Kind = "RETURN"
	KindMove      Kind = "MOVE"
	KindReconcile Kind = "RECONCILE"
)

type Command struct {
	ID                           uuid.UUID
	ExpectedVersion              string
	Kind                         Kind
	Name                         string
	Lines                        []Line
	GoalID, FromGoalID, ToGoalID uuid.UUID
	Amount                       int64
	AnchoredAt                   *time.Time // Optional for reconciliation of free funds only.
}

type Receipt struct {
	CommandID     uuid.UUID
	Kind          Kind
	CreatedGoalID uuid.UUID
	Before        Result
	Sequences     []int64
	State         State
}

func Conflict(code, message string) error {
	return conflict(code, message)
}

// Validate checks the request before looking up a receipt. Time, ownership,
// balances and version comparisons belong to the new command's transaction.
func (c Command) Validate() error {
	if c.ID == uuid.Nil {
		return domain.Validation("command_id", "command ID is required")
	}
	if !utf8.ValidString(c.ExpectedVersion) || strings.TrimSpace(c.ExpectedVersion) == "" {
		return domain.Validation("expected_version", "a version is required")
	}
	if c.Kind != KindCreate && c.Name != "" ||
		c.Kind != KindAllocate && c.Lines != nil ||
		c.Kind != KindReturn && c.GoalID != uuid.Nil ||
		c.Kind != KindMove && (c.FromGoalID != uuid.Nil || c.ToGoalID != uuid.Nil) ||
		c.Kind != KindReconcile && c.AnchoredAt != nil ||
		(c.Kind == KindCreate || c.Kind == KindAllocate) && c.Amount != 0 {
		return domain.Validation("command", "unexpected fields for this command")
	}
	switch c.Kind {
	case KindCreate:
		if !utf8.ValidString(c.Name) || strings.TrimSpace(c.Name) == "" {
			return domain.Validation("name", "a goal name is required")
		}
	case KindAllocate:
		if len(c.Lines) == 0 {
			return domain.Validation("lines", "at least one allocation is required")
		}
		seen := make(map[uuid.UUID]bool, len(c.Lines))
		for _, line := range c.Lines {
			if line.GoalID == uuid.Nil || seen[line.GoalID] {
				return domain.Validation("lines", "each allocation requires a distinct goal ID")
			}
			seen[line.GoalID] = true
			if err := checkAmount(line.Amount); err != nil {
				return err
			}
		}
	case KindReturn:
		if c.GoalID == uuid.Nil {
			return domain.Validation("goal_id", "goal ID is required")
		}
		return checkAmount(c.Amount)
	case KindMove:
		if c.FromGoalID == uuid.Nil {
			return domain.Validation("from_goal_id", "source goal ID is required")
		}
		if c.ToGoalID == uuid.Nil || c.ToGoalID == c.FromGoalID {
			return domain.Validation("to_goal_id", "a different destination goal ID is required")
		}
		return checkAmount(c.Amount)
	case KindReconcile:
		if c.Amount < 0 || c.Amount > domain.MaxMoney {
			return domain.Validation("amount", "must be between 0 and 9007199254740991")
		}
		if at := c.AnchoredAt; at != nil && (at.UTC().Year() < 1 || at.UTC().Year() > 9999) {
			return domain.Validation("anchored_at", "timestamp is out of range")
		}
	default:
		return domain.Validation("kind", "unknown savings command")
	}
	return nil
}

// Apply calculates one validated transfer against the owner's current state.
func (c Command) Apply(state State) (Result, error) {
	switch c.Kind {
	case KindAllocate:
		return Allocate(state.Snapshot, Allocation{Lines: c.Lines})
	case KindReturn:
		return Return(state.Snapshot, ReturnRequest{GoalID: c.GoalID, Amount: c.Amount})
	case KindMove:
		return Move(state.Snapshot, Movement{FromGoalID: c.FromGoalID, ToGoalID: c.ToGoalID, Amount: c.Amount})
	default:
		return Result{}, domain.Validation("kind", "a transfer command is required")
	}
}
