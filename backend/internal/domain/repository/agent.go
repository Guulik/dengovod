package repository

import (
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"

	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// AgentGuard binds an independently approved preview to this database and financial state.
type AgentGuard struct {
	DatasetID       uuid.UUID
	ExpectedVersion string
	Expires         time.Time
	Preview         bool
}

type AgentResult struct {
	Current       domain.EventOccurrence
	Before, After savings.State
	Replay        bool
	OperationID   string
	GoalID        uuid.UUID
}
