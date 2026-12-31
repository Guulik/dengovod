package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/achievements"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// A target's revision identifies the last financial write already committed.
// Read an allocation BEFORE target changes at its own revision. The merged
// stream needs only one copy of each batch receipt, regardless of line count.
const badgeHistory = `
SELECT committed_version AS revision, 0 AS is_target, command_id AS id,
       NULL AS sequence, NULL AS amount, canonical_request, receipt_json
FROM savings_commands WHERE user_id=?1 AND kind='ALLOCATE'
UNION ALL
SELECT financial_revision, 1, goal_id, sequence, amount, NULL, NULL
FROM goal_targets WHERE user_id=?1
ORDER BY revision, is_target, id, sequence`

type badgeTarget struct {
	sequence int64
	amount   sql.NullInt64
}

func earnedBadges(ctx context.Context, tx *sql.Tx, owner uuid.UUID) ([]achievements.Badge, error) {
	targets := make(map[uuid.UUID]badgeTarget)
	var collection achievements.Collection
	var previous int64
	err := readRows(ctx, tx, badgeHistory, owner, func(rows *sql.Rows) error {
		var revision int64
		var targetChange bool
		var id uuid.UUID
		var seq, amount sql.NullInt64
		var request, receipt []byte
		if err := rows.Scan(&revision, &targetChange, &id, &seq, &amount, &request, &receipt); err != nil {
			return err
		}
		if targetChange {
			if id == uuid.Nil || !seq.Valid || seq.Int64 != targets[id].sequence+1 ||
				amount.Valid && (amount.Int64 < 1 || amount.Int64 > domain.MaxMoney) {
				return errors.New("invalid goal target history")
			}
			targets[id] = badgeTarget{sequence: seq.Int64, amount: amount}
			return nil
		}
		if revision <= previous {
			return errors.New("invalid allocation revision")
		}
		previous = revision
		return addAllocationBadges(ctx, &collection, targets, owner, id, revision, request, receipt)
	})
	if err != nil {
		return nil, err
	}
	return collection.Badges(), nil
}

func addAllocationBadges(ctx context.Context, collection *achievements.Collection, targets map[uuid.UUID]badgeTarget,
	owner, id uuid.UUID, revision int64, request, data []byte) error {
	var cmd savingsRequest
	var receipt storedSavingsReceipt
	if err := json.Unmarshal(request, &cmd); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		return err
	}
	if cmd.Format != 1 || cmd.Kind != savings.KindAllocate || cmd.ID != id || cmd.Validate() != nil ||
		receipt.Kind != cmd.Kind || receipt.CommandID != id || receipt.State.Version == "" ||
		len(receipt.Sequences) != len(cmd.Lines) || receipt.RequestDigest != savingsRequestDigest(owner, request) {
		return errors.New("invalid allocation history")
	}
	digest, err := receipt.resultDigest(revision)
	if err != nil {
		return err
	}
	if receipt.ResultDigest != digest {
		return errors.New("allocation receipt checksum mismatch")
	}
	for _, line := range cmd.Lines {
		if err := ctx.Err(); err != nil {
			return err
		}
		before, hadGoal := receipt.Before.Goals[line.GoalID]
		after, hasGoal := receipt.State.Goals[line.GoalID]
		expected, err := domain.AddMoney(before.Balance, line.Amount)
		if err != nil || !hadGoal || !hasGoal || before.Archived || after.Archived || expected != after.Balance {
			return errors.New("inconsistent goal allocation")
		}
		if target := targets[line.GoalID].amount; target.Valid {
			if err := collection.Add(achievements.Deposit{
				GoalID: line.GoalID, Before: before.Balance, After: after.Balance,
				Target: target.Int64, At: receipt.State.AsOf,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
