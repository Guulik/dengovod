package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	db  *sql.DB
	now func() time.Time // clock for legacy writes, sampled under the writer lock
}

func Open(path string) (*Store, error) {
	if path == "" {
		path = "data/dengovod.db"
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	// database/sql may replace a connection after cancellation. Configure
	// the driver so every new connection enforces the same constraints.
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	db, err := sql.Open("sqlite", path+separator+"_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = applyMigrations(context.Background(), db, migrations); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply migrations: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) ProvisionUser(ctx context.Context, login string) (domain.User, error) {
	login = strings.TrimSpace(login)
	if login == "" {
		return domain.User{}, domain.Validation("login", "is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.User{}, err
	}
	defer tx.Rollback()
	var user domain.User
	err = tx.QueryRowContext(ctx, `SELECT id, login, created_at FROM users WHERE login = ? COLLATE NOCASE`, login).
		Scan(&user.ID, &user.Login, &user.CreatedAt)
	if err == nil {
		return user, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, err
	}
	now := time.Now().UTC()
	user = domain.User{ID: uuid.New(), Login: login, CreatedAt: now}
	if _, err = tx.ExecContext(ctx, `INSERT INTO users(id,login,created_at) VALUES(?,?,?)`, user.ID, user.Login, now); err != nil {
		return domain.User{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings(user_id,base_day_cost,horizon_policy,currency,updated_at) VALUES(?,0,'END_OF_MONTH','RUB',?)`, user.ID, now); err != nil {
		return domain.User{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO base_day_cost_history(user_id,effective_from,amount) VALUES(?,'0001-01-01',0)`, user.ID); err != nil {
		return domain.User{}, err
	}
	defaults := []struct {
		name string
		kind domain.EventKind
	}{
		{"Жильё", domain.EventKindExpense}, {"Еда", domain.EventKindExpense},
		{"Транспорт", domain.EventKindExpense}, {"Здоровье", domain.EventKindExpense},
		{"Развлечения", domain.EventKindExpense}, {"Прочее", domain.EventKindExpense},
		{"Зарплата", domain.EventKindIncome}, {"Подработка", domain.EventKindIncome},
		{"Прочее", domain.EventKindIncome},
	}
	for _, item := range defaults {
		var systemCode any
		if item.name == "Зарплата" && item.kind == domain.EventKindIncome {
			systemCode = domain.CategorySystemSalary
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO categories(id,user_id,name,kind,is_default,created_at,system_code) VALUES(?,?,?,?,1,?,?)`,
			uuid.New(), user.ID, item.name, item.kind, now, systemCode); err != nil {
			return domain.User{}, err
		}
	}
	return user, tx.Commit()
}

func (s *Store) UserByID(ctx context.Context, id uuid.UUID) (domain.User, error) {
	var user domain.User
	err := s.db.QueryRowContext(ctx, `SELECT id,login,created_at FROM users WHERE id=?`, id).Scan(&user.ID, &user.Login, &user.CreatedAt)
	return user, normalize(err)
}

func (s *Store) GetSettings(ctx context.Context, userID uuid.UUID) (domain.UserSettings, error) {
	var result domain.UserSettings
	var custom sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT user_id,base_day_cost,horizon_policy,horizon_custom_date,currency,updated_at FROM settings WHERE user_id=?`, userID).
		Scan(&result.UserID, &result.BaseDayCost.Amount, &result.HorizonPolicy, &custom, &result.Currency, &result.UpdatedAt)
	if err != nil {
		return result, normalize(err)
	}
	result.BaseDayCost.Currency = result.Currency
	if custom.Valid {
		date, parseErr := domain.ParseDate(custom.String)
		if parseErr != nil {
			return result, parseErr
		}
		result.HorizonCustomDate = &date
	}
	return result, nil
}

func (s *Store) UpdateSettings(ctx context.Context, value domain.UserSettings) error {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldAmount int64
	if err = tx.QueryRowContext(ctx, `SELECT base_day_cost FROM settings WHERE user_id=?`, value.UserID).Scan(&oldAmount); err != nil {
		return normalize(err)
	}
	var before *domain.FinancialSnapshot
	if oldAmount != value.BaseDayCost.Amount {
		before, err = savingsBeforeChange(ctx, tx, value.UserID)
		if err != nil {
			return err
		}
	}
	var custom any
	if value.HorizonCustomDate != nil {
		custom = value.HorizonCustomDate.String()
	}
	result, err := tx.ExecContext(ctx, `UPDATE settings SET base_day_cost=?,horizon_policy=?,horizon_custom_date=?,currency=?,updated_at=? WHERE user_id=?`,
		value.BaseDayCost.Amount, value.HorizonPolicy, custom, value.Currency, value.UpdatedAt.UTC(), value.UserID)
	if err = affected(result, err); err != nil {
		return err
	}
	if oldAmount != value.BaseDayCost.Amount {
		if _, err = tx.ExecContext(ctx, `INSERT INTO base_day_cost_history(user_id,effective_from,amount) VALUES(?,?,?)`, value.UserID, domain.DateFromTime(value.UpdatedAt).String(), value.BaseDayCost.Amount); err != nil {
			return err
		}
		if err = s.validateSavingsLedger(ctx, tx, value.UserID, before); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CreateAnchor(ctx context.Context, value domain.BalanceAnchor) error {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	goals, moved, err := savingsPresence(ctx, tx, value.UserID, uuid.Nil)
	if err != nil {
		return err
	}
	if goals || moved {
		return &domain.DomainError{Code: "SCOPE_REQUIRED", Message: "reconcile free funds explicitly", Err: domain.ErrConflict}
	}
	if err = insertAnchorTx(ctx, tx, value); err != nil {
		return err
	}
	if err = validateLedger(ctx, tx, value.UserID); err != nil {
		return err
	}
	return tx.Commit()
}

func insertAnchorTx(ctx context.Context, tx *sql.Tx, value domain.BalanceAnchor) error {
	sequence, err := nextSequence(ctx, tx)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO anchors(id,user_id,amount,anchored_at,created_at,sequence) VALUES(?,?,?,?,?,?)`,
		value.ID, value.UserID, value.Amount.Amount, value.AnchoredAt.UTC(), value.CreatedAt.UTC(), sequence); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE settings SET needs_balance_review=0 WHERE user_id=?`, value.UserID); err != nil {
		return err
	}
	return nil
}

func (s *Store) LatestAnchor(ctx context.Context, userID uuid.UUID) (domain.BalanceAnchor, error) {
	var value domain.BalanceAnchor
	rows, err := s.db.QueryContext(ctx, `SELECT id,user_id,amount,anchored_at,created_at,sequence FROM anchors WHERE user_id=?`, userID)
	if err != nil {
		return value, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var a domain.BalanceAnchor
		if err = rows.Scan(&a.ID, &a.UserID, &a.Amount.Amount, &a.AnchoredAt, &a.CreatedAt, &a.Sequence); err != nil {
			return value, err
		}
		if !found || a.AnchoredAt.After(value.AnchoredAt) || (a.AnchoredAt.Equal(value.AnchoredAt) && a.Sequence > value.Sequence) {
			value = a
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		return value, err
	}
	if !found {
		return value, domain.ErrAnchorRequired
	}
	value.Amount.Currency = "RUB"
	return value, nil
}

func eventArgs(value domain.FinancialEvent) []any {
	var category, day, interval, until any
	if value.CategoryID != nil {
		category = *value.CategoryID
	}
	if value.Recurrence.DayOfMonth != nil {
		day = *value.Recurrence.DayOfMonth
	}
	if value.Recurrence.IntervalDays != nil {
		interval = *value.Recurrence.IntervalDays
	}
	if value.Recurrence.Until != nil {
		until = value.Recurrence.Until.String()
	}
	return []any{value.Kind, value.Necessity, value.Amount.Amount, category, value.Comment, value.Recurrence.Type,
		value.Recurrence.StartDate.String(), day, interval, until, value.UpdatedAt.UTC()}
}

func (s *Store) CreateEvent(ctx context.Context, value domain.FinancialEvent) error {
	if err := s.validateCategory(ctx, value.UserID, value.CategoryID); err != nil {
		return err
	}
	return createEvent(ctx, s.db, value)
}

type eventReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type eventWriter interface {
	eventReader
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Migration preflights and compatibility fixtures read pre-010 databases.
func schemaVersion(ctx context.Context, db eventReader) (int, error) {
	var version int
	err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM schema_migrations").Scan(&version)
	return version, err
}

func rangeArgs(event domain.FinancialEvent) (end, minimum any) {
	if event.DateTo != nil {
		end = event.DateTo.String()
	}
	if event.AmountMin != nil {
		minimum = event.AmountMin.Amount
	}
	return end, minimum
}

func createEvent(ctx context.Context, db eventWriter, value domain.FinancialEvent) error {
	args := []any{value.ID, value.UserID}
	args = append(args, eventArgs(value)...)
	args = append(args, value.CreatedAt.UTC())
	columns, values := "", ""
	if value.DateTo != nil || value.AmountMin != nil {
		end, minimum := rangeArgs(value)
		columns, values = ",date_to,amount_min", ",?,?"
		args = append(args, end, minimum)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO financial_events(id,user_id,kind,necessity,amount,category_id,comment,recurrence_type,start_date,day_of_month,interval_days,until_date,updated_at,created_at`+columns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?`+values+`)`, args...)
	return err
}

func (s *Store) UpdateEvent(ctx context.Context, value domain.FinancialEvent) error {
	if err := s.validateCategory(ctx, value.UserID, value.CategoryID); err != nil {
		return err
	}
	return updateEvent(ctx, s.db, value)
}

func updateEvent(ctx context.Context, db eventWriter, value domain.FinancialEvent) error {
	version, err := schemaVersion(ctx, db)
	if err != nil {
		return err
	}
	args := eventArgs(value)
	bounds := ""
	if version >= 10 || value.DateTo != nil || value.AmountMin != nil {
		end, minimum := rangeArgs(value)
		bounds = ",date_to=?,amount_min=?"
		args = append(args, end, minimum)
	}
	args = append(args, value.ID, value.UserID)
	result, err := db.ExecContext(ctx, `UPDATE financial_events SET kind=?,necessity=?,amount=?,category_id=?,comment=?,recurrence_type=?,start_date=?,day_of_month=?,interval_days=?,until_date=?,updated_at=?`+bounds+` WHERE id=? AND user_id=? AND deleted_at IS NULL`, args...)
	return affected(result, err)
}

func (s *Store) DeleteEvent(ctx context.Context, userID, id uuid.UUID) error {
	result, err := s.db.ExecContext(ctx, `UPDATE financial_events SET deleted_at=CURRENT_TIMESTAMP WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, userID)
	return affected(result, err)
}

type scanner interface{ Scan(...any) error }

func scanEvent(row scanner) (domain.FinancialEvent, error) {
	var value domain.FinancialEvent
	var category sql.NullString
	var day, interval sql.NullInt64
	var until, end sql.NullString
	var minimum sql.NullInt64
	var start string
	err := row.Scan(&value.ID, &value.UserID, &value.Kind, &value.Necessity, &value.Amount.Amount, &category,
		&value.Comment, &value.Recurrence.Type, &start, &day, &interval, &until, &value.CreatedAt, &value.UpdatedAt, &end, &minimum)
	if err != nil {
		return value, normalize(err)
	}
	value.Amount.Currency = "RUB"
	value.Recurrence.StartDate, err = domain.ParseDate(start)
	if err != nil {
		return value, err
	}
	if category.Valid {
		id, parseErr := uuid.Parse(category.String)
		if parseErr != nil {
			return value, parseErr
		}
		value.CategoryID = &id
	}
	if day.Valid {
		number := int(day.Int64)
		value.Recurrence.DayOfMonth = &number
	}
	if interval.Valid {
		number := int(interval.Int64)
		value.Recurrence.IntervalDays = &number
	}
	if until.Valid {
		date, parseErr := domain.ParseDate(until.String)
		if parseErr != nil {
			return value, parseErr
		}
		value.Recurrence.Until = &date
	}
	if end.Valid {
		date, err := domain.ParseDate(end.String)
		if err != nil {
			return value, err
		}
		value.DateTo = &date
	}
	if minimum.Valid {
		value.AmountMin = new(domain.Rub(minimum.Int64))
	}
	if end.Valid || minimum.Valid {
		return value, domain.ValidateEvent(value)
	}
	return value, nil
}

func eventSelect(version int) string {
	bounds := "NULL,NULL"
	if version >= 10 {
		bounds = "date_to,amount_min"
	}
	return `SELECT id,user_id,kind,necessity,amount,category_id,comment,recurrence_type,start_date,day_of_month,interval_days,until_date,created_at,updated_at,` + bounds + ` FROM financial_events`
}

func (s *Store) GetEvent(ctx context.Context, userID, id uuid.UUID) (domain.FinancialEvent, error) {
	version, err := schemaVersion(ctx, s.db)
	if err != nil {
		return domain.FinancialEvent{}, err
	}
	return scanEvent(s.db.QueryRowContext(ctx, eventSelect(version)+` WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, userID))
}

func (s *Store) ListEvents(ctx context.Context, userID uuid.UUID) ([]domain.FinancialEvent, error) {
	version, err := schemaVersion(ctx, s.db)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, eventSelect(version)+` WHERE user_id=? AND deleted_at IS NULL ORDER BY created_at,id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.FinancialEvent{}
	for rows.Next() {
		value, scanErr := scanEvent(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// Changing the cost of a completed day can invalidate a later transfer.
func (s *Store) writeOverride(ctx context.Context, userID uuid.UUID, query string, args ...any) error {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := savingsBeforeChange(ctx, tx, userID)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err = affected(result, err); err != nil {
		return err
	}
	if err = s.validateSavingsLedger(ctx, tx, userID, before); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateOverride(ctx context.Context, value domain.DayCostOverride) error {
	return s.writeOverride(ctx, value.UserID, `INSERT INTO day_cost_overrides(id,user_id,date_from,date_to,daily_amount,comment,created_at) VALUES(?,?,?,?,?,?,?)`,
		value.ID, value.UserID, value.DateFrom.String(), value.DateTo.String(), value.DailyAmount.Amount, value.Comment, value.CreatedAt.UTC())
}

func (s *Store) UpdateOverride(ctx context.Context, value domain.DayCostOverride) error {
	return s.writeOverride(ctx, value.UserID, `UPDATE day_cost_overrides SET date_from=?,date_to=?,daily_amount=?,comment=? WHERE id=? AND user_id=?`,
		value.DateFrom.String(), value.DateTo.String(), value.DailyAmount.Amount, value.Comment, value.ID, value.UserID)
}

func (s *Store) DeleteOverride(ctx context.Context, userID, id uuid.UUID) error {
	return s.writeOverride(ctx, userID, `DELETE FROM day_cost_overrides WHERE id=? AND user_id=?`, id, userID)
}

func scanOverride(row scanner) (domain.DayCostOverride, error) {
	var value domain.DayCostOverride
	var from, to string
	err := row.Scan(&value.ID, &value.UserID, &from, &to, &value.DailyAmount.Amount, &value.Comment, &value.CreatedAt, &value.Priority)
	if err != nil {
		return value, normalize(err)
	}
	value.DailyAmount.Currency = "RUB"
	if value.DateFrom, err = domain.ParseDate(from); err != nil {
		return value, err
	}
	value.DateTo, err = domain.ParseDate(to)
	return value, err
}

const overrideSelect = `SELECT id,user_id,date_from,date_to,daily_amount,comment,created_at,rowid FROM day_cost_overrides`

func (s *Store) GetOverride(ctx context.Context, userID, id uuid.UUID) (domain.DayCostOverride, error) {
	return scanOverride(s.db.QueryRowContext(ctx, overrideSelect+` WHERE id=? AND user_id=?`, id, userID))
}

func (s *Store) ListOverrides(ctx context.Context, userID uuid.UUID) ([]domain.DayCostOverride, error) {
	rows, err := s.db.QueryContext(ctx, overrideSelect+` WHERE user_id=? ORDER BY created_at,id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.DayCostOverride{}
	for rows.Next() {
		value, scanErr := scanOverride(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) ListCategories(ctx context.Context, userID uuid.UUID) ([]domain.Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,user_id,name,kind,is_default,created_at,system_code FROM categories WHERE user_id=? ORDER BY kind,name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []domain.Category{}
	for rows.Next() {
		var value domain.Category
		if err = rows.Scan(&value.ID, &value.UserID, &value.Name, &value.Kind, &value.IsDefault, &value.CreatedAt, &value.SystemCode); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) validateCategory(ctx context.Context, userID uuid.UUID, categoryID *uuid.UUID) error {
	if categoryID == nil {
		return nil
	}
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM categories WHERE id=? AND user_id=?`, *categoryID, userID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Validation("category_id", "does not belong to user")
	}
	return err
}

func normalize(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func affected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return domain.ErrNotFound
	}
	return err
}
