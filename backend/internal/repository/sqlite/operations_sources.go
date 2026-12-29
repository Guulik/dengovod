package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// Read both sparse sets in the same snapshot as the journal. Keep broken
// references visible: silently omitting a funding row would charge FREE.
func readOperationSources(ctx context.Context, tx *sql.Tx, owner uuid.UUID, snapshot *domain.FinancialSnapshot) error {
	var funding map[domain.OperationKey]uuid.UUID
	var archived map[domain.OperationKey]bool
	err := readRows(ctx, tx, `SELECT s.event_id,s.original_date,s.goal_id,s.posted,
 p.kind IS 'GOAL',p.archived_at IS NOT NULL FROM (
 SELECT user_id,event_id,original_date,goal_id,0 AS posted FROM savings_plan_sources
 UNION ALL SELECT user_id,event_id,original_date,goal_id,1 FROM savings_funding
 ) s LEFT JOIN savings_pockets p ON p.user_id=s.user_id AND p.id=s.goal_id
 WHERE s.user_id=?`, owner, func(rows *sql.Rows) error {
		var key domain.OperationKey
		var date string
		var goal uuid.UUID
		var posted, valid, inactive bool
		if err := rows.Scan(&key.EventID, &date, &goal, &posted, &valid, &inactive); err != nil {
			return err
		}
		if !valid || goal == uuid.Nil {
			return errors.New("invalid operation goal reference")
		}
		d, err := domain.ParseDate(date)
		if err != nil {
			return err
		}
		key.OriginalDate = d
		if posted {
			if funding == nil {
				funding = make(map[domain.OperationKey]uuid.UUID)
			}
			funding[key] = goal
		} else {
			if snapshot.PlanGoalIDs == nil {
				snapshot.PlanGoalIDs = make(map[domain.OperationKey]uuid.UUID)
				archived = make(map[domain.OperationKey]bool)
			}
			snapshot.PlanGoalIDs[key] = goal
			archived[key] = inactive
		}
		return nil
	})
	if err != nil || len(funding)+len(snapshot.PlanGoalIDs) == 0 {
		return err
	}
	for i := range snapshot.Occurrences {
		o := &snapshot.Occurrences[i]
		key := o.OperationKey()
		delete(archived, key) // A confirmed or cancelled plan may be in the archive.
		if goal, ok := funding[key]; ok {
			if o.Status != domain.OccurrenceConfirmed || o.Kind != domain.EventKindExpense || o.EffectiveAt == nil || o.CountsTowardDayBudget {
				return errors.New("invalid goal-funded fact")
			}
			o.FundingGoalID = goal
			delete(funding, key)
		}
	}
	if len(funding) != 0 {
		return errors.New("missing goal-funded fact")
	}
	if len(snapshot.PlanGoalIDs) != 0 {
		index := domain.NewOperationIndex(snapshot.Events, snapshot.OperationExceptions, maps.Keys(snapshot.PlanGoalIDs))
		for key := range snapshot.PlanGoalIDs {
			plan, exists := index.Plan(key)
			inactive, open := archived[key]
			// Old changes to a series can leave a detached posted fact.
			if open && (!exists || inactive) || exists && plan.Kind != domain.EventKindExpense {
				return errors.New("invalid goal-funded plan")
			}
		}
	}
	return nil
}

// Consent is a set. Do not mutate the caller's slice when canonicalizing it.
func canonicalRestores(ids []uuid.UUID) ([]uuid.UUID, error) {
	if len(ids) > 2 {
		return nil, domain.Validation("restore_archived_goal_ids", "at most two goals can be restored")
	}
	result := slices.Clone(ids)
	slices.SortFunc(result, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	for i, id := range result {
		if id == uuid.Nil || i > 0 && result[i-1] == id {
			return nil, domain.Validation("restore_archived_goal_ids", "must be distinct nonzero goal IDs")
		}
	}
	return result, nil
}

func sourceArchived(ctx context.Context, tx *sql.Tx, owner, goal uuid.UUID) (bool, error) {
	var archived bool
	err := tx.QueryRowContext(ctx, `SELECT archived_at IS NOT NULL FROM savings_pockets
 WHERE user_id=? AND id=? AND kind='GOAL'`, owner, goal).Scan(&archived)
	return archived, normalize(err)
}

func checkOperationSource(ctx context.Context, tx *sql.Tx, owner, goal uuid.UUID, kind domain.EventKind) error {
	if goal == uuid.Nil {
		return nil
	}
	if kind != domain.EventKindExpense {
		return domain.Validation("goal_id", "only expenses can be funded from a goal")
	}
	archived, err := sourceArchived(ctx, tx, owner, goal)
	if err != nil {
		return err
	}
	if archived {
		return operationConflict("GOAL_ARCHIVED", "cannot spend from an archived goal")
	}
	return nil
}

// A correction reverses actual funding, restores the plan, or both.
// Require exactly the archived subset of the affected goals under the lock.
func restoreOperationGoals(ctx context.Context, tx *sql.Tx, owner uuid.UUID, cmd domain.OperationCommand, current domain.EventOccurrence) error {
	var required []uuid.UUID
	for _, id := range []uuid.UUID{current.FundingGoalID, current.PlannedGoalID} {
		if id == uuid.Nil || slices.Contains(required, id) {
			continue
		}
		if cmd.Action == "delete" && id != current.FundingGoalID {
			continue
		}
		archived, err := sourceArchived(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		if archived {
			required = append(required, id)
		}
	}
	for _, id := range cmd.RestoreArchivedGoalIDs {
		if !slices.Contains(required, id) {
			archived, err := sourceArchived(ctx, tx, owner, id)
			if err != nil {
				return err
			}
			if !archived && (id == current.FundingGoalID || id == current.PlannedGoalID) {
				return operationConflict("STALE_VERSION", "goal is already active")
			}
			return domain.Validation("restore_archived_goal_ids", "goal not affected by the correction")
		}
	}
	if len(cmd.RestoreArchivedGoalIDs) != len(required) {
		return operationConflict("GOAL_ARCHIVED", "the affected archived goals require explicit restoration")
	}
	for _, id := range required {
		if err := affected(tx.ExecContext(ctx, `UPDATE savings_pockets SET archived_at=NULL
 WHERE user_id=? AND id=? AND kind='GOAL' AND archived_at IS NOT NULL`, owner, id)); err != nil {
			return err
		}
	}
	return nil
}

func changePlanSource(ctx context.Context, tx *sql.Tx, owner uuid.UUID, key domain.OperationKey, before, after uuid.UUID) error {
	if before == after {
		return nil
	}
	if before != uuid.Nil {
		if err := affected(tx.ExecContext(ctx, `DELETE FROM savings_plan_sources WHERE user_id=? AND event_id=? AND original_date=?`,
			owner, key.EventID, key.OriginalDate.String())); err != nil {
			return err
		}
	}
	if after != uuid.Nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO savings_plan_sources(user_id,event_id,original_date,goal_id) VALUES(?,?,?,?)`,
			owner, key.EventID, key.OriginalDate.String(), after)
		return err
	}
	return nil
}
