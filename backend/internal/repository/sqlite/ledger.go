package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func (s *Store) beginWrite(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Acquire SQLite's writer lock before reading. All confirmation and anchor
	// writers serialize here, including separate Store instances/processes.
	if _, err = tx.ExecContext(ctx, `UPDATE ledger_clock SET value=value WHERE id=1`); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func nextSequence(ctx context.Context, tx *sql.Tx) (int64, error) {
	var seq int64
	err := tx.QueryRowContext(ctx, `UPDATE ledger_clock SET value=value+1 WHERE id=1 RETURNING value`).Scan(&seq)
	return seq, err
}

const occurrenceSelect = `SELECT o.event_id,o.occurrence_date,o.status,o.effective_at,o.sequence,o.kind,o.necessity,o.amount,o.category_id,o.comment,o.counts_toward_day_budget,(e.deleted_at IS NOT NULL)
 FROM occurrence_states o JOIN financial_events e ON e.id=o.event_id`

func scanOccurrence(row scanner) (domain.EventOccurrence, error) {
	var value domain.EventOccurrence
	var date string
	var at sql.NullTime
	var seq sql.NullInt64
	var category sql.NullString
	err := row.Scan(&value.EventID, &date, &value.Status, &at, &seq, &value.Kind, &value.Necessity, &value.Amount.Amount, &category, &value.Comment, &value.CountsTowardDayBudget, &value.SeriesDeleted)
	if err != nil {
		return value, normalize(err)
	}
	value.Date, err = domain.ParseDate(date)
	if err != nil {
		return value, err
	}
	value.Amount.Currency = "RUB"
	if at.Valid {
		v := at.Time.UTC()
		value.EffectiveAt = &v
	}
	value.Sequence = seq.Int64
	if category.Valid {
		id, err := uuid.Parse(category.String)
		if err != nil {
			return value, err
		}
		value.CategoryID = &id
	}
	return value, nil
}

func (s *Store) ChangeOccurrence(ctx context.Context, userID, eventID uuid.UUID, date domain.CalendarDate, change domain.OccurrenceChange) (domain.OccurrenceResult, error) {
	var result domain.OccurrenceResult
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	version, err := schemaVersion(ctx, tx)
	if err != nil {
		return result, err
	}
	event, err := scanEvent(tx.QueryRowContext(ctx, eventSelect(version)+` WHERE id=? AND user_id=?`, eventID, userID))
	if err != nil {
		return result, err
	}
	if event.AmountMin != nil || event.DateTo != nil {
		return result, operationConflict("CLIENT_UPDATE_REQUIRED", "use operation commands for expense ranges")
	}
	var deleted sql.NullTime
	if err = tx.QueryRowContext(ctx, `SELECT deleted_at FROM financial_events WHERE id=? AND user_id=?`, eventID, userID).Scan(&deleted); err != nil {
		return result, err
	}
	if deleted.Valid {
		return result, domain.ErrConflict
	}
	saved, err := scanOccurrence(tx.QueryRowContext(ctx, occurrenceSelect+` WHERE o.event_id=? AND o.user_id=? AND o.occurrence_date=?`, eventID, userID, date.String()))
	exists := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return result, err
	}
	valid := domain.OccursOn(event.Recurrence, date)
	var removed int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM occurrence_unconfirmations WHERE event_id=? AND occurrence_date=?`, eventID, date.String()).Scan(&removed); err != nil {
		return result, err
	}
	if !valid && !(exists && saved.Status == domain.OccurrenceConfirmed) && !(change.Status == domain.OccurrencePlanned && (exists || removed > 0)) {
		return result, domain.ErrNotFound
	}
	before, err := savingsBeforeChange(ctx, tx, userID)
	if err != nil {
		return result, err
	}
	result.EventOccurrence = domain.PlannedOccurrence(event, date)
	switch change.Status {
	case domain.OccurrencePlanned:
		if exists {
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO occurrence_unconfirmations VALUES(?,?)`, eventID, date.String()); err != nil {
				return result, err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM occurrence_states WHERE event_id=? AND user_id=? AND occurrence_date=?`, eventID, userID, date.String()); err != nil {
			return result, err
		}
		result.PlanRestored = valid
	case domain.OccurrenceCancelled:
		if exists && saved.Status == domain.OccurrenceConfirmed {
			return result, domain.ErrConflict
		}
		if !valid {
			return result, domain.ErrNotFound
		}
		result.Status = domain.OccurrenceCancelled
	case domain.OccurrenceConfirmed:
		if exists && saved.Status == domain.OccurrenceConfirmed {
			if (change.EffectiveAt != nil && !change.EffectiveAt.Equal(*saved.EffectiveAt)) ||
				(change.CountsTowardDayBudget != nil && *change.CountsTowardDayBudget != saved.CountsTowardDayBudget) {
				return result, domain.ErrConflict
			}
			result.EventOccurrence = saved
			return result, tx.Commit()
		}
		if !valid {
			return result, domain.ErrNotFound
		}
		if date.After(domain.DateFromTime(change.Now)) {
			return result, domain.Validation("occurrence_date", "cannot confirm a future occurrence")
		}
		at := change.Now.UTC()
		if date.Before(domain.DateFromTime(change.Now)) {
			at = date.Time().Add(12 * time.Hour).UTC()
		}
		if change.EffectiveAt != nil {
			at = change.EffectiveAt.UTC()
		}
		if at.After(change.Now) || at.Year() < 1 || at.Year() > 9999 {
			return result, domain.Validation("effective_at", "must be a non-future timestamp from year 0001")
		}
		budget := change.CountsTowardDayBudget != nil && *change.CountsTowardDayBudget
		if budget && event.Kind != domain.EventKindExpense {
			return result, domain.Validation("counts_toward_day_budget", "is only allowed for expenses")
		}
		seq, err := nextSequence(ctx, tx)
		if err != nil {
			return result, err
		}
		result.Status = domain.OccurrenceConfirmed
		result.EffectiveAt = &at
		result.Sequence = seq
		result.CountsTowardDayBudget = budget
	default:
		return result, domain.Validation("status", "is invalid")
	}
	if change.Status != domain.OccurrencePlanned {
		var category, at, seq any
		if result.CategoryID != nil {
			category = *result.CategoryID
		}
		if result.EffectiveAt != nil {
			at = *result.EffectiveAt
			seq = result.Sequence
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO occurrence_states(event_id,user_id,occurrence_date,status,effective_at,sequence,kind,necessity,amount,category_id,comment,counts_toward_day_budget,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(event_id,occurrence_date) DO UPDATE SET status=excluded.status,effective_at=excluded.effective_at,sequence=excluded.sequence,kind=excluded.kind,necessity=excluded.necessity,amount=excluded.amount,category_id=excluded.category_id,comment=excluded.comment,counts_toward_day_budget=excluded.counts_toward_day_budget,created_at=excluded.created_at`,
			eventID, userID, date.String(), result.Status, at, seq, result.Kind, result.Necessity, result.Amount.Amount, category, result.Comment, result.CountsTowardDayBudget, change.Now.UTC())
		if err != nil {
			return result, err
		}
	}
	// A replay of an existing confirmation already returned above. Only an
	// actual posting or its removal changes the estimate for a plain profile.
	if change.Status == domain.OccurrenceConfirmed || saved.Status == domain.OccurrenceConfirmed {
		err = s.validateOccurrenceBalance(ctx, tx, userID, before, change.Now, saved.EffectiveAt)
	} else {
		err = s.validateSavingsLedger(ctx, tx, userID, before)
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *Store) validateOccurrenceBalance(ctx context.Context, tx *sql.Tx, userID uuid.UUID, before *domain.FinancialSnapshot, now time.Time, removedAt *time.Time) error {
	snapshot, err := financialSnapshotTx(ctx, tx, userID)
	if err != nil {
		return err
	}
	if before != nil {
		return s.validateSavingsHistory(ctx, *before, snapshot)
	}
	if err := validateLedger(ctx, tx, userID); err != nil {
		return err
	}
	check := func(at time.Time) error {
		_, _, err := forecast.EstimatedBalance(ctx, forecast.FromSnapshot(snapshot, at))
		if errors.Is(err, domain.ErrAnchorRequired) {
			return nil
		}
		return err
	}
	if err := check(now); err != nil {
		return err
	}
	// A newer posting may have won the writer lock. Undo can remove
	// that very posting, so retain its timestamp for the second check.
	latest := latestPosting(snapshot, now)
	if removedAt != nil && removedAt.After(latest) {
		latest = *removedAt
	}
	// Waiting for the writer lock can close another Moscow day even
	// without a new posting. Within one day the reserve is unchanged.
	if s.now != nil {
		if locked := s.now(); domain.DateFromTime(locked).After(domain.DateFromTime(latest)) {
			latest = locked
		}
	}
	if latest.After(now) {
		return check(latest)
	}
	return nil
}

// Check all known historical segments inside the writer transaction. Undo can
// overflow too (for example, removing an expense that offset a later income).
func validateLedger(ctx context.Context, tx *sql.Tx, userID uuid.UUID) error {
	rows, err := tx.QueryContext(ctx, `SELECT at,sequence,amount,is_anchor FROM (
 SELECT anchored_at AS at,sequence,amount,1 AS is_anchor FROM anchors WHERE user_id=?
 UNION ALL SELECT effective_at,sequence,CASE kind WHEN 'INCOME' THEN amount ELSE -amount END,0 FROM occurrence_states WHERE user_id=? AND status='CONFIRMED'
 UNION ALL SELECT effective_at,sequence,CASE kind WHEN 'INCOME' THEN amount ELSE -amount END,0 FROM legacy_facts WHERE user_id=?
 ) ORDER BY julianday(at),sequence`, userID, userID, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type point struct {
		at          time.Time
		seq, amount int64
		anchor      bool
	}
	var points []point
	for rows.Next() {
		var p point
		if err = rows.Scan(&p.at, &p.seq, &p.amount, &p.anchor); err != nil {
			return err
		}
		points = append(points, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].at.Equal(points[j].at) {
			return points[i].seq < points[j].seq
		}
		return points[i].at.Before(points[j].at)
	})
	var balance int64
	known := false
	for _, p := range points {
		if p.amount > domain.MaxMoney || p.amount < -domain.MaxMoney {
			return domain.CalculationOverflow()
		}
		if p.anchor {
			balance = p.amount
			known = true
		} else if known {
			balance, err = domain.AddMoney(balance, p.amount)
			if err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func readRows(ctx context.Context, tx *sql.Tx, query string, userID uuid.UUID, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) FinancialSnapshot(ctx context.Context, userID uuid.UUID) (domain.FinancialSnapshot, error) {
	var result domain.FinancialSnapshot
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	result, err = financialSnapshotTx(ctx, tx, userID)
	if err != nil {
		return domain.FinancialSnapshot{}, err
	}
	return result, tx.Commit()
}

func financialSnapshotTx(ctx context.Context, tx *sql.Tx, userID uuid.UUID) (domain.FinancialSnapshot, error) {
	return financialSnapshotPendingTx(ctx, tx, userID, uuid.Nil)
}

// Only a command that is being recorded in this transaction may have no receipt.
func financialSnapshotPendingTx(ctx context.Context, tx *sql.Tx, userID, pending uuid.UUID) (domain.FinancialSnapshot, error) {
	var result domain.FinancialSnapshot
	var err error
	var custom sql.NullString
	v := &result.Settings
	err = tx.QueryRowContext(ctx, `SELECT user_id,base_day_cost,horizon_policy,horizon_custom_date,currency,updated_at,needs_balance_review FROM settings WHERE user_id=?`, userID).
		Scan(&v.UserID, &v.BaseDayCost.Amount, &v.HorizonPolicy, &custom, &v.Currency, &v.UpdatedAt, &result.NeedsBalanceReview)
	if err != nil {
		return result, normalize(err)
	}
	v.BaseDayCost.Currency = v.Currency
	if custom.Valid {
		date, err := domain.ParseDate(custom.String)
		if err != nil {
			return result, err
		}
		v.HorizonCustomDate = &date
	}
	version, err := schemaVersion(ctx, tx)
	if err != nil {
		return result, err
	}
	queries := []struct {
		sql  string
		scan func(*sql.Rows) error
	}{
		{`SELECT id,user_id,name,kind,is_default,created_at,system_code FROM categories WHERE user_id=? ORDER BY kind,name`, func(rows *sql.Rows) error {
			var category domain.Category
			if err := rows.Scan(&category.ID, &category.UserID, &category.Name, &category.Kind, &category.IsDefault, &category.CreatedAt, &category.SystemCode); err != nil {
				return err
			}
			result.Categories = append(result.Categories, category)
			return nil
		}},
		{`SELECT id,user_id,amount,anchored_at,created_at,sequence FROM anchors WHERE user_id=?`, func(rows *sql.Rows) error {
			var a domain.BalanceAnchor
			err := rows.Scan(&a.ID, &a.UserID, &a.Amount.Amount, &a.AnchoredAt, &a.CreatedAt, &a.Sequence)
			a.Amount.Currency = "RUB"
			result.Anchors = append(result.Anchors, a)
			return err
		}},
		{eventSelect(version) + ` WHERE user_id=? AND deleted_at IS NULL ORDER BY created_at,id`, func(rows *sql.Rows) error {
			e, err := scanEvent(rows)
			result.Events = append(result.Events, e)
			return err
		}},
		{occurrenceSelect + ` WHERE o.user_id=? AND e.user_id=o.user_id ORDER BY o.event_id,o.occurrence_date`, func(rows *sql.Rows) error {
			o, err := scanOccurrence(rows)
			result.Occurrences = append(result.Occurrences, o)
			return err
		}},
		{`SELECT id,effective_at,sequence,kind,amount,category_id,comment FROM legacy_facts WHERE user_id=? ORDER BY sequence`, func(rows *sql.Rows) error {
			var o domain.EventOccurrence
			var at time.Time
			var category sql.NullString
			if err := rows.Scan(&o.EventID, &at, &o.Sequence, &o.Kind, &o.Amount.Amount, &category, &o.Comment); err != nil {
				return err
			}
			o.Date = domain.DateFromTime(at)
			o.EffectiveAt = &at
			o.Status = domain.OccurrenceConfirmed
			o.Necessity = domain.NecessityRequired
			o.SeriesDeleted = true
			o.LegacyFact = true
			o.Amount.Currency = "RUB"
			if category.Valid {
				id, err := uuid.Parse(category.String)
				if err != nil {
					return err
				}
				o.CategoryID = &id
			}
			result.LegacyFacts = append(result.LegacyFacts, o)
			return nil
		}},
		{overrideSelect + ` WHERE user_id=? ORDER BY created_at,id`, func(rows *sql.Rows) error {
			o, err := scanOverride(rows)
			result.Overrides = append(result.Overrides, o)
			return err
		}},
		{`SELECT id,effective_from,amount FROM base_day_cost_history WHERE user_id=? ORDER BY effective_from,id`, func(rows *sql.Rows) error {
			var cost domain.DayCostVersion
			var date string
			if err := rows.Scan(&cost.ID, &date, &cost.Amount.Amount); err != nil {
				return err
			}
			d, err := domain.ParseDate(date)
			cost.EffectiveFrom = d
			cost.Amount.Currency = "RUB"
			result.DayCosts = append(result.DayCosts, cost)
			return err
		}},
	}
	for _, q := range queries {
		if err = readRows(ctx, tx, q.sql, userID, q.scan); err != nil {
			return result, err
		}
	}
	var moved bool
	result.HasSavingsGoals, moved, err = savingsPresence(ctx, tx, userID, pending)
	if err == nil && moved {
		result.Transfers, err = readSavingsTransfers(ctx, tx, userID, pending)
	}
	if err == nil {
		err = readOperations(ctx, tx, userID, &result, version)
	}
	return result, err
}

// The 005 preflight reads both the original and upgraded profile before
// operation exceptions exist. An initial revision of zero preserves its digest.
func readOperations(ctx context.Context, tx *sql.Tx, owner uuid.UUID, snapshot *domain.FinancialSnapshot, version int) error {
	if version < 5 {
		return nil
	}
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return err
	}
	snapshot.Revision = rev
	if version < 6 {
		return nil
	}
	err = readRows(ctx, tx, `SELECT event_id,original_date,replacement_id FROM operation_exceptions
        WHERE user_id=? ORDER BY event_id,original_date`, owner, func(rows *sql.Rows) error {
		var ex domain.OperationException
		var date string
		if err := rows.Scan(&ex.Key.EventID, &date, &ex.ReplacementID); err != nil {
			return err
		}
		d, err := domain.ParseDate(date)
		if err != nil {
			return err
		}
		ex.Key.OriginalDate = d
		snapshot.OperationExceptions = append(snapshot.OperationExceptions, ex)
		return nil
	})
	if err != nil || version < 7 {
		return err
	}
	return readOperationSources(ctx, tx, owner, snapshot)
}

// Migration tests and the 005 preflight also read snapshots of older schemas.
// Check both sides of the journal. A missing transfer must not look like an
// empty portfolio to the old API or to a writer validating historical edits.
func savingsPresence(ctx context.Context, tx *sql.Tx, userID, pending uuid.UUID) (goals, moved bool, err error) {
	var migrated bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=5)`).Scan(&migrated); err != nil {
		return false, false, err
	}
	if !migrated {
		// Only an actual pre-005 schema may omit the savings checks.
		var present bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table'
          AND name IN ('savings_pockets','savings_commands','savings_transfers','financial_versions'))`).Scan(&present)
		if err == nil && present {
			err = errors.New("missing savings migration record")
		}
		return false, false, err
	}
	var unfinished bool
	var allowed *uuid.UUID
	if pending != uuid.Nil {
		allowed = &pending
	}
	err = tx.QueryRowContext(ctx, `SELECT
      EXISTS(SELECT 1 FROM savings_pockets WHERE user_id=? AND kind='GOAL'),
      EXISTS(SELECT 1 FROM savings_transfers WHERE user_id=?) OR
      EXISTS(SELECT 1 FROM savings_commands WHERE user_id=? AND kind IN ('ALLOCATE','RETURN','MOVE')),
      EXISTS(SELECT 1 FROM savings_commands WHERE user_id=? AND command_id IS NOT ?
        AND (receipt_json IS NULL OR committed_version IS NULL))`,
		userID, userID, userID, userID, allowed).Scan(&goals, &moved, &unfinished)
	if err == nil && unfinished {
		err = errors.New("incomplete savings command")
	}
	return goals, moved, err
}

// These legacy edits cannot add or remove a savings profile. Capture the
// previous inputs under the writer lock only when capital includes savings.
// Plain profiles keep their existing ledger checks, including pre-005 data.
func savingsBeforeChange(ctx context.Context, tx *sql.Tx, owner uuid.UUID) (*domain.FinancialSnapshot, error) {
	goals, moved, err := savingsPresence(ctx, tx, owner, uuid.Nil)
	if err != nil || !goals && !moved {
		return nil, err
	}
	before, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	return &before, nil
}

func (s *Store) validateSavingsLedger(ctx context.Context, tx *sql.Tx, userID uuid.UUID, before *domain.FinancialSnapshot) error {
	if before == nil {
		return validateLedger(ctx, tx, userID)
	}
	after, err := financialSnapshotTx(ctx, tx, userID)
	if err != nil {
		return err
	}
	return s.validateSavingsHistory(ctx, *before, after)
}

func (s *Store) validateSavingsHistory(ctx context.Context, before, after domain.FinancialSnapshot) error {
	now := s.now().UTC()
	if _, err := forecast.SavingsBalances(ctx, forecast.FromSnapshot(after, latestPosting(after, now))); err != nil {
		return err
	}
	return checkClosingCapitalChange(ctx, forecast.FromSnapshot(before, now), forecast.FromSnapshot(after, now))
}

func latestPosting(snapshot domain.FinancialSnapshot, now time.Time) time.Time {
	// A legacy request can acquire the writer lock after a newer posting.
	// Validate every stored posting even if its request clock was earlier.
	for _, a := range snapshot.Anchors {
		if a.AnchoredAt.After(now) {
			now = a.AnchoredAt
		}
	}
	for _, list := range [][]domain.EventOccurrence{snapshot.Occurrences, snapshot.LegacyFacts} {
		for _, fact := range list {
			if fact.Status == domain.OccurrenceConfirmed && fact.EffectiveAt != nil && fact.EffectiveAt.After(now) {
				now = *fact.EffectiveAt
			}
		}
	}
	for _, t := range snapshot.Transfers {
		if t.EffectiveAt.After(now) {
			now = t.EffectiveAt
		}
	}
	return now
}
