package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestOperationSourcesMigrationFrom006(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "six.db")
	s := savingsVersionFour(t, path)
	s.now = operationNow
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = applyNextMigration(ctx, s.db, items[:6]); err != nil {
			t.Fatal(err)
		}
	}
	u := savingsProfile(t, s, "six")
	ledgerAnchor(t, s, u, 10000, ledgerNow)
	legacy := newOperation(domain.EventKindExpense, 100)
	legacy.CommandID = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	legacy.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	receipt := applyCmd(t, s, u, legacy)
	// Capture the exact v006 canonical shape, independently of the encoder.
	const v6 = `{"CommandID":"00000000-0000-4000-8000-000000000001","Action":"create","Key":{"EventID":"00000000-0000-0000-0000-000000000000","OriginalDate":{"Year":0,"Month":0,"Day":0},"Legacy":false},"ExpectedVersion":"","Plan":{"Date":{"Year":2026,"Month":7,"Day":11},"Kind":"EXPENSE","Necessity":"REQUIRED","Amount":{"Amount":100,"Currency":"RUB"},"CategoryID":null,"Comment":""},"Fact":{"EffectiveAt":"2026-07-11T12:00:00Z","CountsTowardDayBudget":false}}`
	var request string
	if err = s.db.QueryRow("SELECT canonical_request FROM operation_commands").Scan(&request); err != nil || request != v6 {
		t.Fatalf("incompatible request %q, %v", request, err)
	}
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 50)
	interval := 1
	e.Recurrence.Type, e.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &interval
	if err = s.UpdateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	today := e.Recurrence.StartDate
	edit := operationCmd(t, s, u, domain.OperationKey{EventID: e.ID, OriginalDate: today}, "edit")
	edit.Plan = newOperation(domain.EventKindExpense, 70).Plan
	edit.Plan.Date = today.AddDays(1)
	applyCmd(t, s, u, edit)
	applyCmd(t, s, u, operationCmd(t, s, u, domain.OperationKey{EventID: e.ID, OriginalDate: today.AddDays(2)}, "delete"))
	goal := storeSavingsGoal(t, s, u.ID, "Reserve")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 500}}})
	image := func() []any {
		snap := operationSnapshot(t, s, u)
		in := forecast.FromSnapshot(snap, ledgerNow)
		in.RangeFrom, in.RangeTo = today, today.AddDays(3)
		days, err := forecast.CalculateContext(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		in.RangeFrom, in.RangeTo = today.AddDays(5000), today.AddDays(5000)
		distant, err := forecast.OperationDays(ctx, in)
		if err != nil || len(distant.Days[0].Events) != 1 {
			t.Fatalf("lost distant occurrence: %v", err)
		}
		id, err := s.DatasetID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return []any{id, snap, days, distant, operationRows(t, s), verifySourceBalances(t, s, u, 9400, 500, 9900)}
	}
	before := image()
	execSQL(t, s.db, `CREATE TRIGGER abort_007 BEFORE INSERT ON schema_migrations WHEN NEW.version=7 BEGIN SELECT RAISE(ABORT,'stop'); END`)
	schema := snapshot(t, s.db, "SELECT * FROM sqlite_schema ORDER BY name")
	history := snapshot(t, s.db, "SELECT * FROM schema_migrations ORDER BY version")
	if _, err = applyNextMigration(ctx, s.db, items[:7]); err == nil {
		t.Fatal("007 ignored failed metadata")
	}
	if !reflect.DeepEqual(schema, snapshot(t, s.db, "SELECT * FROM sqlite_schema ORDER BY name")) ||
		!reflect.DeepEqual(history, snapshot(t, s.db, "SELECT * FROM schema_migrations ORDER BY version")) || !reflect.DeepEqual(before, image()) {
		t.Fatal("partial 007 migration")
	}
	execSQL(t, s.db, "DROP TRIGGER abort_007")
	if _, err = applyNextMigration(ctx, s.db, items[:7]); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if len(snapshot(t, s.db, "PRAGMA foreign_key_check")) != 0 ||
			len(snapshot(t, s.db, "SELECT * FROM savings_plan_sources UNION ALL SELECT * FROM savings_funding")) != 0 ||
			applyCmd(t, s, u, legacy) != receipt || !reflect.DeepEqual(before, image()) {
			t.Fatal("migration or replay changed dataset, ledger, receipts or forecast")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer s.Close()
	legacy.FundingAware = true
	rejectSource(t, s, u, legacy, "COMMAND_ID_REUSED")
}

func TestOperationSourcesSchemaRejectsInvalidLinks(t *testing.T) {
	s, u := ledgerStore(t)
	other := savingsProfile(t, s, "other")
	foreign := storeSavingsGoal(t, s, other.ID, "foreign")
	active := storeSavingsGoal(t, s, u.ID, "active")
	key := createSourceOperation(t, s, u, goalExpense(100, uuid.Nil))
	applyCmd(t, s, u, sourceCommand(t, s, u, key, "cancel"))
	date := key.OriginalDate.String()
	if _, err := s.db.Exec("INSERT INTO savings_plan_sources VALUES(?,?,?,?)", u.ID, key.EventID, date, foreign); err == nil {
		t.Fatal("accepted foreign goal")
	}
	if _, err := s.db.Exec("INSERT INTO savings_plan_sources VALUES(?,?,?,?)", other.ID, key.EventID, date, foreign); err == nil {
		t.Fatal("accepted foreign event")
	}
	if _, err := s.db.Exec("INSERT INTO savings_funding VALUES(?,?,?,?)", u.ID, key.EventID, date, active); err == nil {
		t.Fatal("funded a cancellation")
	}
	rev := operationSnapshot(t, s, u).Revision
	if _, err := s.db.Exec("INSERT INTO savings_plan_sources VALUES(?,?,?,?)", u.ID, key.EventID, date, active); err != nil {
		t.Fatal(err)
	}
	if operationSnapshot(t, s, u).Revision <= rev {
		t.Fatal("new source did not invalidate version")
	}
	// Even a damaged reference must not be treated as free funds.
	execSQL(t, s.db, "PRAGMA foreign_keys=OFF; DELETE FROM savings_pockets WHERE kind='GOAL'; PRAGMA foreign_keys=ON")
	if _, err := s.FinancialSnapshot(t.Context(), u.ID); err == nil {
		t.Fatal("silently ignored broken goal source")
	}
}
