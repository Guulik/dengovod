package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func savingsRevision(ctx context.Context, tx *sql.Tx, owner uuid.UUID) (int64, error) {
	var rev int64
	err := tx.QueryRowContext(ctx, `SELECT revision FROM financial_versions WHERE user_id=?`, owner).Scan(&rev)
	return rev, normalize(err)
}

func savingsStateTx(ctx context.Context, tx *sql.Tx, owner, pending uuid.UUID, rev int64, now time.Time) (savings.State, error) {
	snapshot, err := financialSnapshotPendingTx(ctx, tx, owner, pending)
	if err != nil {
		return savings.State{}, err
	}
	if snapshot.Revision != rev {
		return savings.State{}, errors.New("inconsistent savings snapshot revision")
	}
	return projectSavingsTx(ctx, tx, snapshot, now)
}

func projectSavingsTx(ctx context.Context, tx *sql.Tx, snapshot domain.FinancialSnapshot, now time.Time) (savings.State, error) {
	var goals []savings.GoalInfo
	err := readRows(ctx, tx, `SELECT id,name,archived_at FROM savings_pockets
 WHERE user_id=? AND kind='GOAL' ORDER BY created_at,id`, snapshot.Settings.UserID, func(rows *sql.Rows) error {
		var goal savings.GoalInfo
		if err := rows.Scan(&goal.ID, &goal.Name, &goal.ArchivedAt); err != nil {
			return err
		}
		goals = append(goals, goal)
		return nil
	})
	if err != nil {
		return savings.State{}, err
	}
	// The as-of projection cannot detect overflow at later postings
	// already committed before a clock rollback.
	if last := latestPosting(snapshot, now); last.After(now) {
		if _, err := forecast.SavingsBalances(ctx, forecast.FromSnapshot(snapshot, last)); err != nil {
			return savings.State{}, err
		}
	}
	return savings.BuildState(ctx, snapshot, goals, snapshot.Revision, now)
}

func (s *Store) SavingsState(ctx context.Context, owner uuid.UUID, clock func() time.Time) (savings.State, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return savings.State{}, err
	}
	defer tx.Rollback()
	// Pin the SQLite read snapshot before sampling the clock.
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return savings.State{}, err
	}
	state, err := savingsStateTx(ctx, tx, owner, uuid.Nil, rev, clock().UTC())
	if err != nil {
		return savings.State{}, err
	}
	if err := tx.Commit(); err != nil {
		return savings.State{}, err
	}
	return state, nil
}

type savingsRequest struct {
	Format int
	savings.Command
}

// Preserve request order and distinguish a missing anchor time from an explicit one.
func canonicalSavingsRequest(cmd savings.Command) (string, error) {
	if cmd.AnchoredAt != nil {
		at := cmd.AnchoredAt.UTC()
		cmd.AnchoredAt = &at
	}
	data, err := json.Marshal(savingsRequest{Format: 1, Command: cmd})
	return string(data), err
}

// Keep the binding internal. A command UUID alone is not unique across owners.
type storedSavingsReceipt struct {
	RequestDigest string
	ResultDigest  string
	savings.Receipt
}

// Check accidental corruption when replaying a receipt. Normal ledger reads
// only need its request binding and sequence numbers.
func (r storedSavingsReceipt) resultDigest(revision int64) (string, error) {
	h := sha256.New()
	err := json.NewEncoder(h).Encode(struct {
		RequestDigest string
		Revision      int64
		savings.Receipt
	}{r.RequestDigest, revision, r.Receipt})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func savingsRequestDigest(owner uuid.UUID, request []byte) string {
	sum := sha256.Sum256(append(owner[:], request...))
	return hex.EncodeToString(sum[:])
}

func savedSavingsReceipt(ctx context.Context, tx *sql.Tx, owner uuid.UUID, cmd savings.Command, request string) (*savings.Receipt, error) {
	var saved string
	var data []byte
	var revision sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT canonical_request,receipt_json,committed_version FROM savings_commands
 WHERE user_id=? AND command_id=?`, owner, cmd.ID).Scan(&saved, &data, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if request != saved {
		return nil, savings.Conflict("COMMAND_ID_REUSED", "command ID was already used with different input")
	}
	var receipt storedSavingsReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, err
	}
	if !revision.Valid || receipt.RequestDigest != savingsRequestDigest(owner, []byte(request)) ||
		receipt.CommandID != cmd.ID || receipt.Kind != cmd.Kind || receipt.State.Version == "" {
		return nil, errors.New("invalid stored savings receipt")
	}
	digest, err := receipt.resultDigest(revision.Int64)
	if err != nil {
		return nil, err
	}
	if receipt.ResultDigest != digest {
		return nil, errors.New("stored savings receipt checksum mismatch")
	}
	return &receipt.Receipt, nil
}

func (s *Store) ApplySavings(ctx context.Context, owner uuid.UUID, cmd savings.Command, clock func() time.Time) (savings.Receipt, error) {
	return s.applySavings(ctx, owner, cmd, clock, nil)
}

func (s *Store) applySavings(ctx context.Context, owner uuid.UUID, cmd savings.Command, clock func() time.Time, agent *agentWrite) (savings.Receipt, error) {
	validationErr := cmd.Validate()
	if validationErr != nil && cmd.ValidateForReplay() != nil {
		return savings.Receipt{}, validationErr
	}
	request, err := canonicalSavingsRequest(cmd)
	if err != nil {
		return savings.Receipt{}, err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return savings.Receipt{}, err
	}
	defer tx.Rollback()
	if agent != nil {
		if err := agent.begin(ctx, tx, clock, owner, cmd.ID, true); err != nil {
			return savings.Receipt{}, err
		}
	}
	saved, err := savedSavingsReceipt(ctx, tx, owner, cmd, request)
	if err != nil {
		return savings.Receipt{}, err
	}
	if saved != nil {
		if agent != nil {
			if err := agent.replay(clock); err != nil {
				return savings.Receipt{}, err
			}
		}
		// The only write was beginWrite's no-op lock acquisition.
		return *saved, nil
	}
	if validationErr != nil {
		return savings.Receipt{}, validationErr
	}

	now := agent.commandTime(clock)
	beforeLedger, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return savings.Receipt{}, err
	}
	before, err := projectSavingsTx(ctx, tx, beforeLedger, now)
	if err != nil {
		return savings.Receipt{}, err
	}
	if agent != nil {
		if err := agent.checkVersion(before); err != nil {
			return savings.Receipt{}, err
		}
	}
	if before.Version != cmd.ExpectedVersion {
		return savings.Receipt{}, savings.Conflict("STALE_VERSION", "financial state has changed")
	}
	if err := affected(tx.ExecContext(ctx, `INSERT INTO savings_commands
 (user_id,command_id,kind,canonical_request,created_at) VALUES(?,?,?,?,?)`,
		owner, cmd.ID, cmd.Kind, request, now)); err != nil {
		return savings.Receipt{}, err
	}
	receipt := savings.Receipt{CommandID: cmd.ID, Kind: cmd.Kind, Before: before.Result}
	var expected *savings.Result
	switch cmd.Kind {
	case savings.KindCreate, savings.KindRename:
		name, nameErr := before.GoalName(cmd.GoalID, cmd.Name)
		if nameErr != nil {
			return savings.Receipt{}, nameErr
		}
		if cmd.Kind == savings.KindCreate {
			receipt.CreatedGoalID = uuid.New()
			result := before.Result
			result.Goals = maps.Clone(result.Goals)
			result.Goals[receipt.CreatedGoalID] = savings.Goal{}
			expected = &result
			err = affected(tx.ExecContext(ctx, `INSERT INTO savings_pockets
 (user_id,id,kind,name,created_at) VALUES(?,?,'GOAL',?,?)`, owner, receipt.CreatedGoalID, name, now))
		} else {
			expected = &before.Result
			err = affected(tx.ExecContext(ctx, `UPDATE savings_pockets SET name=?
 WHERE user_id=? AND id=? AND kind='GOAL' AND archived_at IS NULL`, name, owner, cmd.GoalID))
		}
	case savings.KindArchive, savings.KindRestore:
		var archivedAt *time.Time
		if cmd.Kind == savings.KindArchive {
			if err := before.CheckArchive(cmd.GoalID, beforeLedger); err != nil {
				return savings.Receipt{}, err
			}
			archivedAt = &now
		} else if err := before.CheckRestore(cmd.GoalID); err != nil {
			return savings.Receipt{}, err
		}
		result := before.Result
		result.Goals = maps.Clone(result.Goals)
		goal := result.Goals[cmd.GoalID]
		goal.Archived = archivedAt != nil
		result.Goals[cmd.GoalID] = goal
		expected = &result
		err = affected(tx.ExecContext(ctx, `UPDATE savings_pockets SET archived_at=?
 WHERE user_id=? AND id=? AND kind='GOAL'`, archivedAt, owner, cmd.GoalID))
	case savings.KindReconcile:
		err = reconcileFreeTx(ctx, tx, owner, cmd, now)
	case savings.KindAllocate, savings.KindReturn, savings.KindMove:
		result, applyErr := cmd.Apply(before)
		if applyErr != nil {
			return savings.Receipt{}, applyErr
		}
		expected = &result
		receipt.Sequences, err = recordTransfers(ctx, tx, owner, cmd, now)
	default:
		return savings.Receipt{}, domain.Validation("kind", "unknown savings command")
	}
	if err != nil {
		return savings.Receipt{}, err
	}
	// Anchors and the review flag already advance the revision through triggers.
	if cmd.Kind != savings.KindReconcile {
		if err := affected(tx.ExecContext(ctx, `UPDATE financial_versions SET revision=revision+1 WHERE user_id=?`, owner)); err != nil {
			return savings.Receipt{}, err
		}
	}
	// BuildState checks the full history while projecting the new balances.
	afterLedger, err := financialSnapshotPendingTx(ctx, tx, owner, cmd.ID)
	if err != nil {
		return savings.Receipt{}, err
	}
	afterRev := afterLedger.Revision
	if afterRev <= beforeLedger.Revision {
		return savings.Receipt{}, errors.New("savings command did not advance revision")
	}
	receipt.State, err = projectSavingsTx(ctx, tx, afterLedger, now)
	if err != nil {
		return savings.Receipt{}, err
	}
	if expected != nil && !reflect.DeepEqual(*expected, receipt.State.Result) {
		return savings.Receipt{}, errors.New("stored savings disagree with calculated balances")
	}
	// An allocation can precede a recorded debit after a clock rollback.
	// A later reconciliation can also erase the free leg of a return,
	// leaving less in goals when the remaining day budget is charged.
	if cmd.Kind == savings.KindReconcile || cmd.Kind == savings.KindAllocate || cmd.Kind == savings.KindReturn {
		// projectSavingsTx already checked every earlier day through the
		// last posting. Check the close of its day even across a date rollback.
		last := latestPosting(afterLedger, now)
		if cmd.Kind == savings.KindReconcile || last.After(now) {
			if err := checkClosingCapitalChange(ctx, forecast.FromSnapshot(beforeLedger, last), forecast.FromSnapshot(afterLedger, last)); err != nil {
				return savings.Receipt{}, err
			}
		}
	}
	if cmd.Kind == savings.KindReconcile {
		// A past anchor can be superseded or followed by later movements.
		setsCurrent := cmd.AnchoredAt == nil || cmd.AnchoredAt.Equal(now)
		if receipt.State.NeedsBalanceReview || !maps.Equal(receipt.State.Goals, before.Goals) ||
			receipt.State.Free == nil || setsCurrent && *receipt.State.Free != cmd.Amount {
			return savings.Receipt{}, errors.New("stored reconciliation disagrees with command")
		}
	}
	if agent != nil {
		agent.result.After = receipt.State
	}
	receipt.State = receipt.State.ReceiptState()
	stored := storedSavingsReceipt{RequestDigest: savingsRequestDigest(owner, []byte(request)), Receipt: receipt}
	stored.ResultDigest, err = stored.resultDigest(afterRev)
	if err != nil {
		return savings.Receipt{}, err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return savings.Receipt{}, err
	}
	if err := affected(tx.ExecContext(ctx, `UPDATE savings_commands SET receipt_json=?, committed_version=?
 WHERE user_id=? AND command_id=?`, string(data), afterRev, owner, cmd.ID)); err != nil {
		return savings.Receipt{}, err
	}
	if err := agent.finish(tx, clock); err != nil {
		return savings.Receipt{}, err
	}
	return receipt, nil
}

func reconcileFreeTx(ctx context.Context, tx *sql.Tx, owner uuid.UUID, cmd savings.Command, now time.Time) error {
	at := now
	if cmd.AnchoredAt != nil {
		at = cmd.AnchoredAt.UTC()
	}
	if at.After(now) || at.Year() < 1 || at.Year() > 9999 {
		return domain.Validation("anchored_at", "must be a non-future timestamp from year 0001")
	}
	return insertAnchorTx(ctx, tx, domain.BalanceAnchor{
		ID: uuid.New(), UserID: owner, Amount: domain.Rub(cmd.Amount), AnchoredAt: at, CreatedAt: now,
	})
}
