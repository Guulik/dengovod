// Package play describes optional challenges. It never posts financial entries.
package play

import (
	"strings"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/achievements"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

type Command struct {
	ID                      uuid.UUID
	Action, ExpectedVersion string
	GoalID                  uuid.UUID
	FinancialVersion        string
	TargetSequence          int64
	Deadline                string
	ExtraDays               int
}

func (c Command) Validate() error {
	if c.ID == uuid.Nil || strings.TrimSpace(c.ExpectedVersion) == "" {
		return domain.Validation("command_id", "a command ID and settings version are required")
	}
	switch c.Action {
	case "enable", "disable", "stop_boss", "stop_save", "stop_runway":
		return nil
	case "save", "boss", "runway":
		if c.GoalID == uuid.Nil || strings.TrimSpace(c.FinancialVersion) == "" {
			return domain.Validation("goal_id", "a goal and financial version are required")
		}
	default:
		return domain.Validation("action", "invalid play action")
	}
	if c.Action == "save" {
		_, err := domain.ParseDate(c.Deadline)
		return err
	}
	if c.Action == "runway" && (c.ExtraDays < 1 || c.ExtraDays > 366) {
		return domain.Validation("extra_days", "expected 1 to 366 days")
	}
	return nil
}

type Settings struct {
	Version    string
	Enabled    bool
	BossGoalID *uuid.UUID
}

type State struct {
	Settings
	FinancialVersion   string
	FinanceUnavailable bool
	Today              domain.CalendarDate
	Badges             []achievements.Badge
	BadgeError         bool
	Challenges         []Challenge
}

type Challenge struct {
	Kind                                string
	GoalID                              uuid.UUID
	Deadline                            *string
	Target                              *int64
	InitialDays, ExtraDays, CurrentDays *int
	Status                              string
}

// The first 366 covered days give a lower bound, never an exact baseline.
func CheckRunwayStart(initial, extra int) error {
	if initial < 0 || initial >= 366 {
		return savings.Conflict("RUNWAY_UNAVAILABLE", "an exact starting duration is required")
	}
	if extra < 1 || extra > 366-initial {
		return domain.Validation("extra_days", "requested increase exceeds the calculation window")
	}
	return nil
}

func (c Challenge) SaveStatus(today domain.CalendarDate, balance int64, active bool) string {
	if today.String() > *c.Deadline {
		return "expired"
	}
	if !active {
		return "unavailable"
	}
	if balance >= *c.Target {
		return "success"
	}
	return "active"
}

func (c Challenge) RunwayStatus() string {
	if c.CurrentDays == nil {
		return "unavailable"
	}
	if *c.CurrentDays >= *c.InitialDays+*c.ExtraDays {
		return "success"
	}
	return "active"
}
