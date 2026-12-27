package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

// The version row switches financialSnapshotTx to the new schema. Check it
// and the ordinary profile estimates while 005 can still be rolled back.
func verifySavingsMigration(ctx context.Context, tx *sql.Tx, items []migration, asOf time.Time, before []byte) error {
	applied, err := appliedMigrations(ctx, tx, items)
	if err != nil {
		return err
	}
	if applied != 5 {
		return errors.New("unexpected savings migration history")
	}
	var broken bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("foreign key violation")
	}
	// The old schema's separate foreign keys do not enforce owner equality.
	// A mismatched occurrence would be silently filtered out of both snapshots.
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM occurrence_states o JOIN financial_events e ON o.event_id=e.id
 WHERE o.user_id<>e.user_id)`).Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("occurrence owner mismatch")
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM users u
 LEFT JOIN savings_pockets p ON p.user_id=u.id AND p.kind='FREE' AND p.archived_at IS NULL
 LEFT JOIN financial_versions v ON v.user_id=u.id
 WHERE p.id IS NULL OR v.revision IS NULL)
 OR EXISTS(SELECT 1 FROM savings_pockets WHERE kind<>'FREE')
 OR EXISTS(SELECT 1 FROM savings_commands)
 OR EXISTS(SELECT 1 FROM savings_transfers)`).Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("invalid savings initialization")
	}
	after, err := savingsMigrationDigest(ctx, tx, asOf, true)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, after) {
		return errors.New("migration changed financial data or balances")
	}
	return nil
}

// Stream one profile at a time in owner order. A nil amount is distinct from
// zero. Include history and plans even if they do not affect today's balance.
func savingsMigrationDigest(ctx context.Context, tx *sql.Tx, asOf time.Time, migrated bool) ([]byte, error) {
	if !migrated {
		if err := validateSavingsMigrationAmounts(ctx, tx); err != nil {
			return nil, err
		}
	}
	var dataset uuid.UUID
	var sequence int64
	if err := tx.QueryRowContext(ctx, "SELECT dataset_id,value FROM dataset_identity,ledger_clock WHERE singleton=1 AND id=1").Scan(&dataset, &sequence); err != nil {
		return nil, err
	}
	if dataset.Version() != 4 || dataset.Variant() != uuid.RFC4122 {
		return nil, errors.New("invalid dataset identity")
	}
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode([]any{dataset, sequence}); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,login,created_at FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner domain.User
		if err := rows.Scan(&owner.ID, &owner.Login, &owner.CreatedAt); err != nil {
			return nil, err
		}
		snapshot, err := financialSnapshotTx(ctx, tx, owner.ID)
		if err != nil {
			return nil, err
		}
		// No goals exist at upgrade. Compare the ordinary estimate on both
		// sides, without replaying past reserves under new goal-write rules.
		// Every posted segment must still be representable.
		if err := validateLedger(ctx, tx, owner.ID); err != nil {
			return nil, err
		}
		input := forecast.FromSnapshot(snapshot, asOf)
		balance, _, err := forecast.EstimatedBalance(ctx, input)
		var amount *int64
		var reserveOverflow bool
		var problem *domain.DomainError
		switch {
		case err == nil:
			amount = &balance.Amount
		case errors.Is(err, domain.ErrAnchorRequired):
			// Unknown, including profiles with plans but no reconciliation.
		case errors.As(err, &problem) && problem.Code == "CALCULATION_OVERFLOW":
			if _, _, err := forecast.ActualBalance(ctx, input); err != nil {
				return nil, err
			}
			reserveOverflow = true
		default:
			return nil, err
		}
		if err := encoder.Encode([]any{owner, snapshot, amount, reserveOverflow}); err != nil {
			return nil, err
		}
	}
	return hash.Sum(nil), rows.Err()
}

// Plans, cancelled occurrences and pre-anchor facts can be invisible to the
// current estimate. Validate stored kopecks independently of the projection.
func validateSavingsMigrationAmounts(ctx context.Context, tx *sql.Tx) error {
	var invalid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (
 SELECT amount AS value, 0 AS minimum FROM anchors
 UNION ALL SELECT base_day_cost,0 FROM settings
 UNION ALL SELECT amount,0 FROM base_day_cost_history
 UNION ALL SELECT daily_amount,0 FROM day_cost_overrides
 UNION ALL SELECT amount,1 FROM financial_events
 UNION ALL SELECT amount,1 FROM occurrence_states
 UNION ALL SELECT amount,1 FROM legacy_facts
 UNION ALL SELECT amount,1 FROM actual_transactions
 UNION ALL SELECT amount,1 FROM event_occurrence_overrides WHERE amount IS NOT NULL
 ) WHERE typeof(value)<>'integer' OR value NOT BETWEEN minimum AND ?)`, domain.MaxMoney).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return domain.CalculationOverflow()
	}
	return nil
}
