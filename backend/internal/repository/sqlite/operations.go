package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func operationConflict(code, message string) error {
	return &domain.DomainError{Code: code, Message: message, Err: domain.ErrConflict}
}

// ExecuteOperation serializes replay, plan lookup and the financial effect.
// In particular a retry of an undo must never remove a later confirmation.
func (s *Store) ExecuteOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand, clock func() time.Time) (domain.OperationReceipt, error) {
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
	request, err := json.Marshal(cmd)
	if err != nil {
		return empty, err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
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
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}

	now := clock().UTC()
	if cmd.Fact != nil && cmd.Fact.EffectiveAt.After(now) {
		return empty, domain.Validation("effective_at", "must be a non-future timestamp")
	}
	snapshot, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return empty, err
	}
	result, err := applyOperation(ctx, tx, snapshot, cmd, now)
	if err != nil {
		return empty, err
	}
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return empty, err
	}
	result.Version = strconv.FormatInt(rev, 10)
	encoded, err := json.Marshal(result)
	if err != nil {
		return empty, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO operation_commands(user_id,command_id,canonical_request,receipt_json,created_at)
 VALUES(?,?,?,?,?)`, owner, cmd.CommandID, string(request), string(encoded), now); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	return result, nil
}

func currentOperation(snapshot domain.FinancialSnapshot, key domain.OperationKey) (domain.EventOccurrence, bool) {
	plan, exists := snapshot.OperationPlan(key)
	states := snapshot.Occurrences
	if key.Legacy {
		states = snapshot.LegacyFacts
	}
	for _, o := range states {
		if o.OperationKey() == key {
			return o, exists
		}
	}
	return plan, exists
}

func applyOperation(ctx context.Context, tx *sql.Tx, snapshot domain.FinancialSnapshot, cmd domain.OperationCommand, now time.Time) (domain.OperationReceipt, error) {
	owner := snapshot.Settings.UserID
	key := cmd.Key
	var result domain.OperationReceipt
	var current domain.EventOccurrence
	var hasPlan bool
	if cmd.Action != "create" {
		current, hasPlan = currentOperation(snapshot, key)
		if current.Status == "" {
			return result, domain.ErrNotFound
		}
		if cmd.ExpectedVersion != strconv.FormatInt(snapshot.Revision, 10) {
			return result, operationConflict("STALE_VERSION", "operation snapshot has changed")
		}
	}
	conflict := operationConflict("OCCURRENCE_CONFLICT", "operation status does not allow this action")
	switch cmd.Action {
	case "create", "edit":
		if cmd.Action == "edit" && current.Status != domain.OccurrencePlanned {
			return result, conflict
		}
		if cmd.Plan == nil {
			return result, domain.Validation("plan", "is required")
		}
		event, err := operationEvent(snapshot, *cmd.Plan, now)
		if err != nil {
			return result, err
		}
		if cmd.Action == "edit" {
			return domain.OperationReceipt{OperationID: key.String()}, editOperation(ctx, tx, snapshot, key, event)
		}
		if cmd.Fact != nil && cmd.Plan.Date.After(domain.DateFromTime(now)) {
			return result, domain.Validation("plan.date", "cannot confirm a future plan")
		}
		if err = createEvent(ctx, tx, event); err != nil {
			return result, err
		}
		current = domain.PlannedOccurrence(event, cmd.Plan.Date)
		key = current.OperationKey()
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
		if err := checkOperationCategory(snapshot, current.CategoryID, current.Kind); err != nil {
			return result, err
		}
		if err := confirmOperation(ctx, tx, owner, current, *cmd.Fact, now); err != nil {
			return result, err
		}
	case "restore", "unconfirm", "delete":
		if cmd.Action == "restore" && (current.Status != domain.OccurrenceCancelled || !hasPlan) ||
			cmd.Action == "unconfirm" && current.Status != domain.OccurrenceConfirmed {
			return result, conflict
		}
		if current.Status != domain.OccurrencePlanned {
			if err := removeOperationState(ctx, tx, owner, key); err != nil {
				return result, err
			}
		}
		if cmd.Action == "delete" && !key.Legacy {
			if err := deleteOperation(ctx, tx, snapshot, key, now); err != nil {
				return result, err
			}
		}
		result.PlanRestored = cmd.Action != "delete" && hasPlan
	default:
		return result, domain.Validation("action", "is invalid")
	}
	result.OperationID = key.String()
	if cmd.Fact != nil || current.Status == domain.OccurrenceConfirmed {
		return result, validateOperationBalance(ctx, tx, owner, now, cmd.Fact, current)
	}
	return result, nil
}

// A new posting follows every anchor at that instant. A removed posting keeps
// its original position even if a later reconciliation has the same timestamp.
func validateOperationBalance(ctx context.Context, tx *sql.Tx, owner uuid.UUID, now time.Time, added *domain.OperationFact, removed domain.EventOccurrence) error {
	after, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return err
	}
	through := latestPosting(after, now)
	if removed.EffectiveAt != nil && removed.EffectiveAt.After(through) {
		through = *removed.EffectiveAt
	}
	if !after.HasSavingsGoals && len(after.Transfers) == 0 && len(after.Anchors) > 1 {
		// An old reserve can overflow before a later reconciliation. Preserve the
		// raw ledger checks, but only replay estimates from the affected segment.
		if err = validateLedger(ctx, tx, owner); err != nil {
			return err
		}
		var previous *domain.BalanceAnchor
		var anchors []domain.BalanceAnchor
		for _, a := range after.Anchors {
			before := false
			if added != nil {
				before = !a.AnchoredAt.After(added.EffectiveAt)
			} else {
				before = a.AnchoredAt.Before(*removed.EffectiveAt) || a.AnchoredAt.Equal(*removed.EffectiveAt) && a.Sequence < removed.Sequence
			}
			if !before {
				anchors = append(anchors, a)
			} else if previous == nil || a.AnchoredAt.After(previous.AnchoredAt) || a.AnchoredAt.Equal(previous.AnchoredAt) && a.Sequence > previous.Sequence {
				previous = &a
			}
		}
		if previous != nil {
			anchors = append(anchors, *previous)
		}
		after.Anchors = anchors
	}
	_, err = forecast.SavingsBalances(ctx, forecast.FromSnapshot(after, through))
	return err
}

func operationEvent(snapshot domain.FinancialSnapshot, p domain.OperationPlan, now time.Time) (domain.FinancialEvent, error) {
	e := domain.FinancialEvent{ID: uuid.New(), UserID: snapshot.Settings.UserID, Kind: p.Kind, Necessity: p.Necessity, Amount: p.Amount, CategoryID: p.CategoryID, Comment: p.Comment,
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
		if c.ID == *id && c.Kind == kind {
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
	at := fact.EffectiveAt
	if fact.CountsTowardDayBudget && o.Kind != domain.EventKindExpense {
		return domain.Validation("counts_toward_day_budget", "is only allowed for expenses")
	}
	seq, err := nextSequence(ctx, tx)
	if err != nil {
		return err
	}
	o.Status = domain.OccurrenceConfirmed
	o.EffectiveAt = &at
	o.Sequence = seq
	o.CountsTowardDayBudget = fact.CountsTowardDayBudget
	return insertOperationState(ctx, tx, owner, o, now)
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
