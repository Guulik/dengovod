package service

import (
	"context"
	"strconv"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// ExecuteOperation checks only the command itself. The store checks replay,
// ownership, revision and execution time under the same write lock.
func (a *App) ExecuteOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand) (domain.OperationReceipt, error) {
	if err := ValidateOperation(cmd); err != nil {
		return domain.OperationReceipt{}, err
	}
	return a.store.ExecuteOperation(ctx, owner, cmd, a.Now)
}

func ValidateOperation(cmd domain.OperationCommand) error {
	if cmd.CommandID == uuid.Nil {
		return domain.Validation("command_id", "must be a non-zero UUID")
	}
	if cmd.Action == "create" {
		if cmd.Key != (domain.OperationKey{}) || cmd.ExpectedVersion != "" {
			return domain.Validation("operation_id", "create must not specify an operation or version")
		}
	} else {
		if cmd.Key.EventID == uuid.Nil {
			return domain.Validation("operation_id", "is required")
		}
		version, err := strconv.ParseInt(cmd.ExpectedVersion, 10, 64)
		if err != nil || version < 0 || strconv.FormatInt(version, 10) != cmd.ExpectedVersion {
			return domain.Validation("expected_version", "must be a decimal revision from the calendar")
		}
	}
	if len(cmd.RestoreArchivedGoalIDs) > 0 {
		if !cmd.FundingAware || cmd.Action != "unconfirm" && cmd.Action != "delete" && cmd.Action != "restore" {
			return domain.Validation("restore_archived_goal_ids", "unexpected goal restoration")
		}
		seen := make(map[uuid.UUID]bool)
		for _, id := range cmd.RestoreArchivedGoalIDs {
			if id == uuid.Nil || seen[id] {
				return domain.Validation("restore_archived_goal_ids", "expected distinct non-zero goal IDs")
			}
			seen[id] = true
		}
	}
	if cmd.Fact != nil && cmd.Fact.GoalID != uuid.Nil {
		if !cmd.FundingAware || cmd.Fact.CountsTowardDayBudget || cmd.Plan != nil && cmd.Plan.Kind != domain.EventKindExpense {
			return domain.Validation("fact", "only expenses outside the day budget may use a goal")
		}
	}
	switch cmd.Action {
	case "create", "edit":
		if cmd.Plan == nil {
			return domain.Validation("plan", "is required")
		}
		if cmd.Action == "edit" && cmd.Fact != nil {
			return domain.Validation("fact", "is not allowed when editing a plan")
		}
		if cmd.Fact != nil && (cmd.Plan.DateTo != nil || cmd.Plan.AmountMin != nil || cmd.Fact.Amount != nil) {
			return domain.Validation("plan", "create with fact requires one exact date and price")
		}
		if cmd.Plan.GoalID != uuid.Nil && (!cmd.FundingAware || cmd.Plan.Kind != domain.EventKindExpense) {
			return domain.Validation("plan", "only expenses may use a goal")
		}
		return validateOperationPlan(*cmd.Plan)
	case "confirm":
		if cmd.Fact == nil {
			return domain.Validation("fact", "is required")
		}
	case "delete", "cancel", "restore", "unconfirm":
		if cmd.Fact != nil {
			return domain.Validation("fact", "is not allowed for this action")
		}
	default:
		return domain.Validation("action", "is invalid")
	}
	if cmd.Plan != nil {
		return domain.Validation("plan", "is only allowed for create and edit")
	}
	return nil
}

func validateOperationPlan(plan domain.OperationPlan) error {
	if plan.Amount.Currency != "RUB" {
		return domain.Validation("currency", "must be RUB")
	}
	return domain.ValidateEvent(domain.FinancialEvent{
		Kind: plan.Kind, Necessity: plan.Necessity, Amount: plan.Amount, DateTo: plan.DateTo, AmountMin: plan.AmountMin,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: plan.Date},
	})
}
