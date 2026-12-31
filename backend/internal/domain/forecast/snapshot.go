package forecast

import (
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

// FromSnapshot keeps all balance projections on the same set of ledger inputs.
func FromSnapshot(s domain.FinancialSnapshot, now time.Time) Input {
	return Input{
		Revision: s.Revision, PlanGoalIDs: s.PlanGoalIDs, OperationExceptions: s.OperationExceptions,
		Anchors: s.Anchors, Settings: s.Settings, Events: s.Events, Occurrences: s.Occurrences,
		LegacyFacts: s.LegacyFacts, Transfers: s.Transfers, Overrides: s.Overrides, DayCosts: s.DayCosts, AsOf: now.UTC(),
	}
}
