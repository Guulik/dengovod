package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

// Translate a validated command to its ordered legs. A nil goal denotes FREE.
func transferLines(cmd savings.Command) []savings.Movement {
	switch cmd.Kind {
	case savings.KindAllocate:
		lines := make([]savings.Movement, len(cmd.Lines))
		for i, line := range cmd.Lines {
			lines[i] = savings.Movement{ToGoalID: line.GoalID, Amount: line.Amount}
		}
		return lines
	case savings.KindReturn:
		return []savings.Movement{{FromGoalID: cmd.GoalID, Amount: cmd.Amount}}
	case savings.KindMove:
		return []savings.Movement{{FromGoalID: cmd.FromGoalID, ToGoalID: cmd.ToGoalID, Amount: cmd.Amount}}
	default:
		return nil
	}
}

func recordTransfers(ctx context.Context, tx *sql.Tx, owner uuid.UUID, cmd savings.Command, now time.Time) ([]int64, error) {
	var freeID uuid.UUID
	if cmd.Kind != savings.KindMove {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM savings_pockets WHERE user_id=? AND kind='FREE'`, owner).Scan(&freeID); err != nil {
			return nil, err
		}
	}
	lines := transferLines(cmd)
	sequences := make([]int64, len(lines))
	for i, line := range lines {
		if line.FromGoalID == uuid.Nil {
			line.FromGoalID = freeID
		}
		if line.ToGoalID == uuid.Nil {
			line.ToGoalID = freeID
		}
		seq, err := nextSequence(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := affected(tx.ExecContext(ctx, `INSERT INTO savings_transfers
 (user_id,command_id,line_no,from_id,to_id,amount,effective_at,sequence) VALUES(?,?,?,?,?,?,?,?)`,
			owner, cmd.ID, i, line.FromGoalID, line.ToGoalID, line.Amount, now, seq)); err != nil {
			return nil, err
		}
		sequences[i] = seq
	}
	return sequences, nil
}

// Compare the two sides independently: a join alone can hide a deleted batch
// or a transfer whose command or pocket no longer belongs to this owner.
func readSavingsTransfers(ctx context.Context, tx *sql.Tx, owner, pending uuid.UUID) ([]domain.SavingsTransfer, error) {
	type batch struct {
		lines     []savings.Movement
		at        time.Time
		sequences []int64
		next      int
	}
	batches := make(map[uuid.UUID]*batch)
	err := readRows(ctx, tx, `SELECT command_id,kind,canonical_request,created_at,
 json_extract(receipt_json,'$.Sequences'),json_extract(receipt_json,'$.RequestDigest'),
 committed_version IS NOT NULL, CASE WHEN receipt_json IS NULL AND committed_version IS NULL
 THEN (SELECT value FROM ledger_clock WHERE id=1) END
 FROM savings_commands WHERE user_id=? AND kind IN ('ALLOCATE','RETURN','MOVE')`, owner, func(rows *sql.Rows) error {
		var id uuid.UUID
		var kind savings.Kind
		var request, sequences []byte
		var digest sql.NullString
		var committed bool
		var pendingLast sql.NullInt64
		var b batch
		if err := rows.Scan(&id, &kind, &request, &b.at, &sequences, &digest, &committed, &pendingLast); err != nil {
			return err
		}
		var saved savingsRequest
		if err := json.Unmarshal(request, &saved); err != nil {
			return err
		}
		if saved.Format != 1 || saved.ID != id || saved.Kind != kind || saved.Validate() != nil {
			return errors.New("invalid saved transfer command")
		}
		b.lines = transferLines(saved.Command)
		// While holding the writer lock, the as-yet unreceipted batch
		// owns the last consecutive numbers allocated by nextSequence.
		if pendingLast.Valid && id == pending && pending != uuid.Nil {
			b.sequences = make([]int64, len(b.lines))
			for i := range b.sequences {
				b.sequences[i] = pendingLast.Int64 - int64(len(b.lines)-1-i)
			}
		} else {
			if !committed || digest.String != savingsRequestDigest(owner, request) {
				return errors.New("missing or mismatched transfer receipt")
			}
			if err := json.Unmarshal(sequences, &b.sequences); err != nil {
				return err
			}
			if len(b.sequences) != len(b.lines) {
				return errors.New("transfer count disagrees with receipt")
			}
		}
		batches[id] = &b
		return nil
	})
	if err != nil {
		return nil, err
	}

	var transfers []domain.SavingsTransfer
	err = readRows(ctx, tx, `SELECT t.command_id,t.line_no,src.kind,src.id,dst.kind,dst.id,t.amount,t.effective_at,t.sequence
 FROM savings_transfers t
 LEFT JOIN savings_pockets src ON src.user_id=t.user_id AND src.id=t.from_id
 LEFT JOIN savings_pockets dst ON dst.user_id=t.user_id AND dst.id=t.to_id
 WHERE t.user_id=? ORDER BY t.sequence`, owner, func(rows *sql.Rows) error {
		var id uuid.UUID
		var index int
		var from, to string
		var v domain.SavingsTransfer
		if err := rows.Scan(&id, &index, &from, &v.FromGoalID, &to, &v.ToGoalID, &v.Amount, &v.EffectiveAt, &v.Sequence); err != nil {
			return err
		}
		if from == "FREE" {
			v.FromGoalID = uuid.Nil
		}
		if to == "FREE" {
			v.ToGoalID = uuid.Nil
		}
		b := batches[id]
		if b == nil || index != b.next || !v.EffectiveAt.Equal(b.at) ||
			b.sequences[index] != v.Sequence {
			return errors.New("transfer order or time disagrees with command")
		}
		line := b.lines[index]
		if v.FromGoalID != line.FromGoalID || v.ToGoalID != line.ToGoalID || v.Amount != line.Amount {
			return errors.New("transfer disagrees with command")
		}
		b.next++
		if b.next == len(b.lines) {
			delete(batches, id)
		}
		transfers = append(transfers, v)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(batches) != 0 {
		return nil, errors.New("missing savings transfers")
	}
	return transfers, nil
}
