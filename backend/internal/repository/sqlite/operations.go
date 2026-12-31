package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func operationConflict(code, message string) error {
	return &domain.DomainError{Code: code, Message: message, Err: domain.ErrConflict}
}

// ExecuteOperation serializes replay, plan lookup and the financial effect.
// In particular a retry of an undo must never remove a later confirmation.
func (s *Store) ExecuteOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand, clock func() time.Time) (domain.OperationReceipt, error) {
	return s.executeOperation(ctx, owner, cmd, clock, nil)
}

func (s *Store) executeOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand, clock func() time.Time, agent *agentWrite) (domain.OperationReceipt, error) {
	var empty domain.OperationReceipt
	if cmd.CommandID == uuid.Nil {
		return empty, domain.Validation("command_id", "is required")
	}
	if cmd.Fact != nil {
		fact := *cmd.Fact
		fact.EffectiveAt = fact.EffectiveAt.UTC()
		if fact.EffectiveAt.Year() < 1 || fact.EffectiveAt.Year() > 9999 {
			return empty, domain.Validation("effective_at", "timestamp outside supported years")
		}
		cmd.Fact = &fact
	}
	restores, err := canonicalRestores(cmd.RestoreArchivedGoalIDs)
	if err != nil {
		return empty, err
	}
	cmd.RestoreArchivedGoalIDs = restores
	request, err := json.Marshal(cmd)
	if err != nil {
		return empty, err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	if agent != nil {
		if err := agent.begin(ctx, tx, clock, owner, cmd.CommandID, false); err != nil {
			return empty, err
		}
		if cmd.ExpectedDatasetID != uuid.Nil && cmd.ExpectedDatasetID != agent.guard.DatasetID {
			return empty, operationConflict("DATASET_CHANGED", "command belongs to a different dataset")
		}
	} else if cmd.ExpectedDatasetID != uuid.Nil {
		if err := checkDataset(ctx, tx, cmd.ExpectedDatasetID); err != nil {
			return empty, err
		}
	}
	var saved, receipt string
	err = tx.QueryRowContext(ctx, `SELECT canonical_request,receipt_json FROM operation_commands WHERE user_id=? AND command_id=?`, owner, cmd.CommandID).Scan(&saved, &receipt)
	if err == nil {
		if saved != string(request) {
			return empty, operationConflict("COMMAND_ID_REUSED", "command_id already used with different parameters")
		}
		var result domain.OperationReceipt
		if err := json.Unmarshal([]byte(receipt), &result); err != nil {
			return empty, err
		}
		if agent != nil {
			if err := agent.replay(clock); err != nil {
				return empty, err
			}
		}
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}

	now := agent.commandTime(clock)
	snapshot, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return empty, err
	}
	if agent != nil {
		before, err := projectSavingsTx(ctx, tx, snapshot, now)
		if err != nil {
			return empty, err
		}
		if err := agent.checkVersion(before); err != nil {
			return empty, err
		}
	}
	if !cmd.FundingAware && (snapshot.HasSavingsGoals || len(restores) != 0 ||
		cmd.Plan != nil && cmd.Plan.GoalID != uuid.Nil || cmd.Fact != nil && cmd.Fact.GoalID != uuid.Nil) {
		return empty, operationConflict("CLIENT_UPDATE_REQUIRED", "use a client that supports operation sources")
	}
	if cmd.Fact != nil && cmd.Fact.EffectiveAt.After(now) {
		return empty, domain.Validation("effective_at", "must be a non-future timestamp")
	}
	if len(restores) != 0 && cmd.Action != "unconfirm" && cmd.Action != "restore" && cmd.Action != "delete" {
		return empty, domain.Validation("restore_archived_goal_ids", "only allowed when correcting an operation")
	}
	var current domain.EventOccurrence
	if cmd.Action != "create" {
		current = currentOperation(snapshot, cmd.Key)
		if current.Status == "" {
			return empty, domain.ErrNotFound
		}
		if cmd.ExpectedVersion != strconv.FormatInt(snapshot.Revision, 10) {
			return empty, operationConflict("STALE_VERSION", "operation snapshot has changed")
		}
		if agent != nil {
			agent.result.Current = current
		}
	}
	result, err := applyOperation(ctx, tx, snapshot, cmd, current, now)
	if err != nil {
		return empty, err
	}
	after, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return empty, err
	}
	if err := validateOperationChange(ctx, tx, snapshot, after, cmd, current, now); err != nil {
		return empty, err
	}
	if agent != nil {
		agent.result.After, err = projectSavingsTx(ctx, tx, after, now)
		if err != nil {
			return empty, err
		}
	}
	result.Version = strconv.FormatInt(after.Revision, 10)
	encoded, err := json.Marshal(result)
	if err != nil {
		return empty, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO operation_commands(user_id,command_id,canonical_request,receipt_json,created_at)
 VALUES(?,?,?,?,?)`, owner, cmd.CommandID, string(request), string(encoded), now); err != nil {
		return empty, err
	}
	if err = agent.finish(tx, clock); err != nil {
		return empty, err
	}
	return result, nil
}

func currentOperation(snapshot domain.FinancialSnapshot, key domain.OperationKey) domain.EventOccurrence {
	plan, exists := snapshot.OperationPlan(key)
	states := snapshot.Occurrences
	if key.Legacy {
		states = snapshot.LegacyFacts
	}
	for _, o := range states {
		if o.OperationKey() == key {
			o.PlanMissing = !exists
			if exists {
				o.ScheduledDate = plan.PlanDate()
				o.DateTo, o.AmountMin = plan.DateTo, plan.AmountMin
				o.PlannedGoalID = plan.PlannedGoalID
				if o.Status == domain.OccurrenceConfirmed && plan.AmountMin != nil {
					o.PlannedAmount = &plan.Amount
				}
			}
			return o
		}
	}
	return plan
}

func applyOperation(ctx context.Context, tx *sql.Tx, snapshot domain.FinancialSnapshot, cmd domain.OperationCommand, current domain.EventOccurrence, now time.Time) (domain.OperationReceipt, error) {
	owner := snapshot.Settings.UserID
	key := cmd.Key
	var result domain.OperationReceipt
	conflict := operationConflict("OCCURRENCE_CONFLICT", "operation status does not allow this action")
	switch cmd.Action {
	case "create", "edit":
		if cmd.Action == "edit" && current.Status != domain.OccurrencePlanned {
			return result, conflict
		}
		if cmd.Plan == nil {
			return result, domain.Validation("plan", "is required")
		}
		if cmd.Action == "edit" && !cmd.RangeAware && (current.DateTo != nil || current.AmountMin != nil) {
			return result, operationConflict("CLIENT_UPDATE_REQUIRED", "use a client that supports expense ranges")
		}
		if cmd.Fact != nil && (cmd.Plan.DateTo != nil || cmd.Plan.AmountMin != nil) {
			return result, domain.Validation("plan", "ranges require a separate confirmation")
		}
		event, err := operationEvent(snapshot, *cmd.Plan, now)
		if err != nil {
			return result, err
		}
		if err := checkOperationSource(ctx, tx, owner, cmd.Plan.GoalID, event.Kind); err != nil {
			return result, err
		}
		if cmd.Action == "edit" {
			if err := editOperation(ctx, tx, snapshot, key, event); err != nil {
				return result, err
			}
			return domain.OperationReceipt{OperationID: key.String()}, changePlanSource(ctx, tx, owner, key, current.PlannedGoalID, cmd.Plan.GoalID)
		}
		if cmd.Fact != nil && cmd.Plan.Date.After(domain.DateFromTime(now)) {
			return result, domain.Validation("plan.date", "cannot confirm a future plan")
		}
		if err = createEvent(ctx, tx, event); err != nil {
			return result, err
		}
		current = domain.PlannedOccurrence(event, cmd.Plan.Date)
		key = current.OperationKey()
		if err = changePlanSource(ctx, tx, owner, key, uuid.Nil, cmd.Plan.GoalID); err != nil {
			return result, err
		}
		if cmd.Fact != nil {
			if err = confirmOperation(ctx, tx, owner, current, *cmd.Fact, now); err != nil {
				return result, err
			}
		}
	case "cancel", "confirm":
		if current.Status != domain.OccurrencePlanned {
			return result, conflict
		}
		if cmd.Action == "cancel" {
			current.Status = domain.OccurrenceCancelled
			return domain.OperationReceipt{OperationID: key.String()}, insertOperationState(ctx, tx, owner, current, now)
		}
		if cmd.Fact == nil {
			return result, domain.Validation("fact", "is required")
		}
		if current.PlanDate().After(domain.DateFromTime(now)) {
			return result, conflict
		}
		if err := checkOperationCategory(snapshot, current.CategoryID, ""); err != nil {
			return result, err
		}
		if err := confirmOperation(ctx, tx, owner, current, *cmd.Fact, now); err != nil {
			return result, err
		}
	case "restore", "unconfirm", "delete":
		if cmd.Action == "restore" && (current.Status != domain.OccurrenceCancelled || current.PlanMissing) ||
			cmd.Action == "unconfirm" && current.Status != domain.OccurrenceConfirmed {
			return result, conflict
		}
		if err := restoreOperationGoals(ctx, tx, owner, cmd, current); err != nil {
			return result, err
		}
		if current.FundingGoalID != uuid.Nil {
			if err := affected(tx.ExecContext(ctx, `DELETE FROM savings_funding WHERE user_id=? AND event_id=? AND original_date=?`,
				owner, key.EventID, key.OriginalDate.String())); err != nil {
				return result, err
			}
		}
		if current.Status != domain.OccurrencePlanned {
			if err := removeOperationState(ctx, tx, owner, key); err != nil {
				return result, err
			}
		}
		if cmd.Action == "delete" || current.PlanMissing {
			if err := changePlanSource(ctx, tx, owner, key, snapshot.PlanGoalIDs[key], uuid.Nil); err != nil {
				return result, err
			}
		}
		if cmd.Action == "delete" && !key.Legacy {
			if err := deleteOperation(ctx, tx, snapshot, key, now); err != nil {
				return result, err
			}
		}
		result.PlanRestored = cmd.Action != "delete" && !current.PlanMissing
	default:
		return result, domain.Validation("action", "is invalid")
	}
	result.OperationID = key.String()
	return result, nil
}

func operationEvent(snapshot domain.FinancialSnapshot, p domain.OperationPlan, now time.Time) (domain.FinancialEvent, error) {
	e := domain.FinancialEvent{ID: uuid.New(), UserID: snapshot.Settings.UserID, Kind: p.Kind, Necessity: p.Necessity, Amount: p.Amount, DateTo: p.DateTo, AmountMin: p.AmountMin, CategoryID: p.CategoryID, Comment: p.Comment,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: p.Date}, CreatedAt: now, UpdatedAt: now}
	if _, err := domain.ParseDate(p.Date.String()); err != nil {
		return e, err
	}
	if p.Amount.Currency != "RUB" {
		return e, domain.Validation("currency", "must be RUB")
	}
	if err := domain.ValidateEvent(e); err != nil {
		return e, err
	}
	return e, checkOperationCategory(snapshot, e.CategoryID, e.Kind)
}

func checkOperationCategory(snapshot domain.FinancialSnapshot, id *uuid.UUID, kind domain.EventKind) error {
	if id == nil {
		return nil
	}
	for _, c := range snapshot.Categories {
		// A pre-006 plan may have a category of another kind. Confirm it
		// unchanged, but only when its category is still owned by this profile.
		if c.ID == *id && (kind == "" || c.Kind == kind) {
			return nil
		}
	}
	return domain.Validation("category_id", "category must belong to the user and match the operation kind")
}

func replacementID(snapshot domain.FinancialSnapshot, key domain.OperationKey) *uuid.UUID {
	for _, ex := range snapshot.OperationExceptions {
		if ex.Key == key {
			return ex.ReplacementID
		}
	}
	return nil
}

func editOperation(ctx context.Context, tx *sql.Tx, snapshot domain.FinancialSnapshot, key domain.OperationKey, event domain.FinancialEvent) error {
	if id := replacementID(snapshot, key); id != nil {
		event.ID = *id
		return updateEvent(ctx, tx, event)
	}
	if err := createEvent(ctx, tx, event); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO operation_exceptions(user_id,event_id,original_date,replacement_id) VALUES(?,?,?,?)`, event.UserID, key.EventID, key.OriginalDate.String(), event.ID)
	return err
}

func deleteOperation(ctx context.Context, tx *sql.Tx, snapshot domain.FinancialSnapshot, key domain.OperationKey, now time.Time) error {
	owner := snapshot.Settings.UserID
	if id := replacementID(snapshot, key); id != nil {
		if err := affected(tx.ExecContext(ctx, `UPDATE financial_events SET deleted_at=? WHERE user_id=? AND id=? AND deleted_at IS NULL`, now, owner, *id)); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `UPDATE operation_exceptions SET replacement_id=NULL WHERE user_id=? AND event_id=? AND original_date=?`, owner, key.EventID, key.OriginalDate.String()))
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO operation_exceptions(user_id,event_id,original_date) VALUES(?,?,?)`, owner, key.EventID, key.OriginalDate.String())
	return err
}

func confirmOperation(ctx context.Context, tx *sql.Tx, owner uuid.UUID, o domain.EventOccurrence, fact domain.OperationFact, now time.Time) error {
	if (o.AmountMin != nil) != (fact.Amount != nil) {
		return domain.Validation("fact.amount", "provide the actual price only for a variable price plan")
	}
	if fact.Amount != nil {
		if fact.Amount.Currency != "RUB" || fact.Amount.Amount < 1 || fact.Amount.Amount > domain.MaxMoney {
			return domain.Validation("fact.amount", "expected a positive RUB amount within range")
		}
		o.Amount = *fact.Amount
	}
	at := fact.EffectiveAt
	if fact.CountsTowardDayBudget && (o.Kind != domain.EventKindExpense || fact.GoalID != uuid.Nil) {
		return domain.Validation("counts_toward_day_budget", "is only allowed for expenses from free funds")
	}
	if err := checkOperationSource(ctx, tx, owner, fact.GoalID, o.Kind); err != nil {
		return err
	}
	seq, err := nextSequence(ctx, tx)
	if err != nil {
		return err
	}
	o.Status = domain.OccurrenceConfirmed
	o.EffectiveAt = &at
	o.Sequence = seq
	o.CountsTowardDayBudget = fact.CountsTowardDayBudget
	if err := insertOperationState(ctx, tx, owner, o, now); err != nil {
		return err
	}
	if fact.GoalID != uuid.Nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO savings_funding(user_id,event_id,original_date,goal_id) VALUES(?,?,?,?)`,
			owner, o.EventID, o.Date.String(), fact.GoalID)
	}
	return err
}

func insertOperationState(ctx context.Context, tx *sql.Tx, owner uuid.UUID, o domain.EventOccurrence, now time.Time) error {
	var seq any
	if o.EffectiveAt != nil {
		seq = o.Sequence
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO occurrence_states(event_id,user_id,occurrence_date,status,effective_at,sequence,kind,necessity,amount,category_id,comment,counts_toward_day_budget,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, o.EventID, owner, o.Date.String(), o.Status, o.EffectiveAt, seq, o.Kind, o.Necessity, o.Amount.Amount, o.CategoryID, o.Comment, o.CountsTowardDayBudget, now)
	return err
}

func removeOperationState(ctx context.Context, tx *sql.Tx, owner uuid.UUID, key domain.OperationKey) error {
	if key.Legacy {
		return affected(tx.ExecContext(ctx, `DELETE FROM legacy_facts WHERE user_id=? AND id=?`, owner, key.EventID))
	}
	return affected(tx.ExecContext(ctx, `DELETE FROM occurrence_states WHERE user_id=? AND event_id=? AND occurrence_date=?`, owner, key.EventID, key.OriginalDate.String()))
}
