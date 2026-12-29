package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
)

func TestExpenseRangeMigrationRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	old := savingsVersionFour(t, path)
	old.now = operationNow
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for range items[4:9] {
		if _, err := applyNextMigration(t.Context(), old.db, items[:9]); err != nil {
			t.Fatal(err)
		}
	}
	u := savingsProfile(t, old, "migration-rollback")
	create := newOperation(domain.EventKindExpense, 600)
	receipt := applyCmd(t, old, u, create)
	before := operationRows(t, old)
	const schema = "SELECT * FROM sqlite_schema ORDER BY name"
	original := snapshot(t, old.db, schema)
	items[9].script += "; SELECT * FROM missing_after_both_columns"
	if _, err := applyNextMigration(t.Context(), old.db, items[:10]); err == nil {
		t.Fatal("expected failure after both ALTERs")
	}
	version, err := schemaVersion(t.Context(), old.db)
	if err != nil || version != 9 || !reflect.DeepEqual(original, snapshot(t, old.db, schema)) || !reflect.DeepEqual(before, operationRows(t, old)) {
		t.Fatalf("partial migration, version=%d err=%v", version, err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := applyCmd(t, s, u, create); got != receipt || !reflect.DeepEqual(before, operationRows(t, s)) {
		t.Fatal("upgrade after rollback changed existing operations")
	}
	for _, set := range []string{
		"date_to=start_date", "date_to='2026-09-31'", "date_to='invalid'", "amount_min=0", "amount_min=amount",
		"amount_min=1.5", "amount_min=1,kind='INCOME'", "date_to='2026-10-01',recurrence_type='EVERY_N_DAYS',interval_days=1",
	} {
		if _, err := s.db.Exec("UPDATE financial_events SET " + set); err == nil {
			t.Fatalf("accepted %s", set)
		}
	}
}

func TestExpenseRangeReplacementBoundOnlyEdit(t *testing.T) {
	s, u := ledgerStore(t)
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 600)
	e.Recurrence.Type = domain.RecurrenceEveryNDays
	e.Recurrence.IntervalDays = new(1)
	if err := s.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	first := e.Recurrence.StartDate
	key := domain.OperationKey{EventID: e.ID, OriginalDate: first.AddDays(1)}
	edit := operationCmd(t, s, u, key, "edit")
	edit.RangeAware = true
	edit.Plan = newOperation(domain.EventKindExpense, 180_000).Plan
	edit.Plan.Date = first.AddDays(2)
	edit.Plan.DateTo = new(first.AddDays(3))
	edit.Plan.AmountMin = new(domain.Rub(130_000))
	initial := applyCmd(t, s, u, edit)
	replacement := replacementID(operationSnapshot(t, s, u), key)
	if replacement == nil {
		t.Fatal("no replacement")
	}
	check := func() {
		t.Helper()
		snap := operationSnapshot(t, s, u)
		if id := replacementID(snap, key); id == nil || *id != *replacement {
			t.Fatal("changed internal replacement ID")
		}
		for _, offset := range []int{0, 1, 2, 3, 4000} {
			k := domain.OperationKey{EventID: e.ID, OriginalDate: first.AddDays(offset)}
			o, ok := snap.OperationPlan(k)
			if !ok || o.OperationKey() != k {
				t.Fatalf("lost operation %s", k.String())
			}
			if k == key {
				if o.Amount != edit.Plan.Amount || o.PlanDate() != edit.Plan.Date || !reflect.DeepEqual(o.DateTo, edit.Plan.DateTo) || !reflect.DeepEqual(o.AmountMin, edit.Plan.AmountMin) {
					t.Fatalf("replacement: %+v", o)
				}
			} else if o.Amount != e.Amount || o.DateTo != nil || o.AmountMin != nil || o.PlanDate() != k.OriginalDate {
				t.Fatalf("changed neighbor %+v", o)
			}
		}
	}
	check()
	previous := initial.Version
	for _, change := range []func(){
		func() { edit.Plan.DateTo = new(first.AddDays(4)) },
		func() { edit.Plan.AmountMin = new(domain.Rub(125_000)) },
		func() { edit.Plan.DateTo = nil; edit.Plan.AmountMin = nil },
	} {
		change()
		next := operationCmd(t, s, u, key, "edit")
		next.RangeAware = true
		next.Plan = edit.Plan
		updated := applyCmd(t, s, u, next)
		if updated.Version == previous {
			t.Fatal("changing only a bound must advance the revision")
		}
		previous = updated.Version
		check()
	}
}

func TestExpenseRangeEveningOverflowWithBrokenHorizon(t *testing.T) {
	s, u := ledgerStore(t)
	ctx := t.Context()
	july := ledgerDate("2026-07-31")
	today := july.AddDays(1)
	now := july.Time().Add(12 * time.Hour)
	clock := func() time.Time { return now }
	s.now = clock
	settings := operationSnapshot(t, s, u).Settings
	settings.BaseDayCost, settings.UpdatedAt = domain.Rub(1), now
	settings.HorizonPolicy = domain.HorizonEndOfMonth
	if err := s.UpdateSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	ledgerAnchor(t, s, u, 0, now)
	execute := func(cmd domain.OperationCommand) domain.OperationKey {
		t.Helper()
		receipt, err := s.ExecuteOperation(ctx, u.ID, cmd, clock)
		if err != nil {
			t.Fatal(err)
		}
		key, err := domain.ParseOperationKey(receipt.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	expired := newOperation(domain.EventKindExpense, domain.MaxMoney)
	expired.Plan.Date, expired.Plan.DateTo = july.AddDays(-2), new(july.AddDays(-1))
	key := execute(expired)
	future := newOperation(domain.EventKindExpense, domain.MaxMoney)
	future.Plan.Date = today.AddDays(1)
	later := execute(future)
	now = now.AddDate(0, 0, 1)
	input := forecast.FromSnapshot(operationSnapshot(t, s, u), now)
	input.RangeFrom, input.RangeTo = today, today
	_, err := forecast.CalculateContext(ctx, input)
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	input.Settings.HorizonPolicy, input.Settings.HorizonCustomDate = domain.HorizonCustomDate, &today
	start, err := forecast.CalculateContext(ctx, input)
	if err != nil || start.Summary.CurrentBalance.Amount != -1 || start.Days[0].ExpectedBalance.Amount != -2 {
		t.Fatalf("expected -1 now and -2 tonight, got %+v, %v", start, err)
	}
	before := operationRows(t, s)
	edit := operationCmd(t, s, u, key, "edit")
	edit.RangeAware = true
	edit.Plan = expired.Plan
	edit.Plan.DateTo = &today
	_, err = s.ExecuteOperation(ctx, u.ID, edit, clock)
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	if !reflect.DeepEqual(before, operationRows(t, s)) {
		t.Fatal("failed extension changed data or revision")
	}

	// Reaching the exact lower bound is valid even though tomorrow still overflows.
	edit.Plan.Amount = domain.Rub(domain.MaxMoney - 2)
	execute(edit)
	execute(operationCmd(t, s, u, later, "delete"))
	repair := operationCmd(t, s, u, key, "edit")
	repair.RangeAware = true
	repair.Plan = edit.Plan
	repair.Plan.Amount = domain.Rub(1)
	execute(repair)
	input = forecast.FromSnapshot(operationSnapshot(t, s, u), now)
	input.RangeFrom, input.RangeTo = today, today
	fixed, err := forecast.CalculateContext(ctx, input)
	if err != nil || fixed.Days[0].ExpectedBalance.Amount != -3 {
		t.Fatalf("repair failed: %+v, %v", fixed, err)
	}
}
