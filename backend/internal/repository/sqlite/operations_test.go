package sqlite

import (
	"errors"

	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func operationNow() time.Time { return ledgerNow }

func operationSnapshot(t *testing.T, s *Store, u domain.User) domain.FinancialSnapshot {
	t.Helper()
	snap, err := s.FinancialSnapshot(t.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func operationRows(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	rows := legacySavingsRows(t, s)
	for _, table := range []string{"legacy_facts", "operation_exceptions", "operation_commands"} {
		rows[table] = snapshot(t, s.db, "SELECT * FROM "+table+" ORDER BY rowid")
	}
	return rows
}

func operationCmd(t *testing.T, s *Store, u domain.User, key domain.OperationKey, action string) domain.OperationCommand {
	t.Helper()
	return domain.OperationCommand{CommandID: uuid.New(), Key: key, ExpectedVersion: strconv.FormatInt(operationSnapshot(t, s, u).Revision, 10), Action: action}
}

func applyCmd(t *testing.T, s *Store, u domain.User, cmd domain.OperationCommand) domain.OperationReceipt {
	t.Helper()
	receipt, err := s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
	if err != nil {
		t.Fatalf("%s: %v", cmd.Action, err)
	}
	if receipt.Version == "" || receipt.OperationID == "" || cmd.Action != "create" && cmd.Key.String() != receipt.OperationID {
		t.Fatalf("bad receipt %+v", receipt)
	}
	return receipt
}

func rejectCmd(t *testing.T, s *Store, u domain.User, cmd domain.OperationCommand, want error) {
	t.Helper()
	before := operationRows(t, s)
	receipt, err := s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
	if !errors.Is(err, want) || receipt != (domain.OperationReceipt{}) || !reflect.DeepEqual(before, operationRows(t, s)) {
		t.Fatalf("%s: want %v without writes, got %+v, %v", cmd.Action, want, receipt, err)
	}
}

func newOperation(kind domain.EventKind, amount int64) domain.OperationCommand {
	return domain.OperationCommand{Action: "create", CommandID: uuid.New(), Plan: &domain.OperationPlan{Kind: kind, Amount: domain.Rub(amount), Necessity: domain.NecessityRequired, Date: domain.DateFromTime(ledgerNow)}}
}

func TestOperationDetachedPlanLifecycle(t *testing.T) {
	s, u := ledgerStore(t)
	ctx := t.Context()
	ledgerAnchor(t, s, u, 10000, ledgerNow)
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 600)
	days := 1
	e.Recurrence.Type = domain.RecurrenceEveryNDays
	e.Recurrence.IntervalDays = &days
	if err := s.UpdateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	today := e.Recurrence.StartDate
	key := domain.OperationKey{EventID: e.ID, OriginalDate: today.AddDays(1)}
	edit := operationCmd(t, s, u, key, "edit")
	edit.Plan = newOperation(domain.EventKindExpense, 650).Plan
	edit.Plan.Comment = "Tickets"
	edit.Plan.Necessity = domain.NecessityOptional
	for _, c := range operationSnapshot(t, s, u).Categories {
		if c.Kind == edit.Plan.Kind {
			edit.Plan.CategoryID = &c.ID
			break
		}
	}
	edit.Plan.Date = today.AddDays(2)
	applyCmd(t, s, u, edit)
	snap := operationSnapshot(t, s, u)
	id := replacementID(snap, key)
	if id == nil {
		t.Fatal("no replacement")
	}
	confirm := operationCmd(t, s, u, key, "confirm")
	confirm.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, CountsTowardDayBudget: true}
	rejectCmd(t, s, u, confirm, domain.ErrConflict)
	confirm.Fact.EffectiveAt = ledgerNow.Add(time.Nanosecond)
	rejectCmd(t, s, u, confirm, domain.ErrValidation)
	confirm.Fact.EffectiveAt = ledgerNow
	categoryID := edit.Plan.CategoryID
	edit = operationCmd(t, s, u, key, "edit")
	edit.Plan = &domain.OperationPlan{Date: today, Kind: domain.EventKindExpense, Amount: domain.Rub(650), Comment: "Tickets", Necessity: domain.NecessityOptional, CategoryID: categoryID}
	applyCmd(t, s, u, edit)
	snap = operationSnapshot(t, s, u)
	if len(snap.Events) != 2 || *replacementID(snap, key) != *id {
		t.Fatal("second edit created another replacement")
	}
	rejectCmd(t, s, u, operationCmd(t, s, u, domain.OperationKey{EventID: *id, OriginalDate: today}, "delete"), domain.ErrNotFound)
	rejectCmd(t, s, u, confirm, domain.ErrConflict)
	applyCmd(t, s, u, operationCmd(t, s, u, key, "cancel"))
	if !applyCmd(t, s, u, operationCmd(t, s, u, key, "restore")).PlanRestored {
		t.Fatal("lost cancelled plan")
	}
	confirm.ExpectedVersion = operationCmd(t, s, u, key, "confirm").ExpectedVersion
	applyCmd(t, s, u, confirm)
	snap = operationSnapshot(t, s, u)
	o := snap.Occurrences[0]
	if len(snap.Occurrences) != 1 || o.OperationKey() != key || o.Amount.Amount != 650 || o.Comment != "Tickets" || o.Necessity != domain.NecessityOptional || o.CategoryID == nil || *o.CategoryID != *edit.Plan.CategoryID || !o.CountsTowardDayBudget || ledgerBalance(t, s, u) != 9350 {
		t.Fatalf("wrong posting %+v", o)
	}
	edit.ExpectedVersion = operationCmd(t, s, u, key, "edit").ExpectedVersion
	edit.CommandID = uuid.New()
	rejectCmd(t, s, u, edit, domain.ErrConflict)
	undo := operationCmd(t, s, u, key, "unconfirm")
	restored := applyCmd(t, s, u, undo)
	plan, ok := operationSnapshot(t, s, u).OperationPlan(key)
	if !restored.PlanRestored || !ok || plan.PlanDate() != today || plan.Amount != o.Amount || plan.Comment != o.Comment {
		t.Fatalf("lost plan: %+v", plan)
	}
	confirm.CommandID = uuid.New()
	confirm.ExpectedVersion = restored.Version
	applyCmd(t, s, u, confirm)
	if got := applyCmd(t, s, u, undo); got != restored || ledgerBalance(t, s, u) != 9350 {
		t.Fatal("undo replay removed new posting")
	}
	undo.CommandID = uuid.New()
	rejectCmd(t, s, u, undo, domain.ErrConflict)
	del := operationCmd(t, s, u, key, "delete")
	deleted := applyCmd(t, s, u, del)
	if deleted.PlanRestored || applyCmd(t, s, u, del) != deleted || ledgerBalance(t, s, u) != 10000 {
		t.Fatal("unsafe delete replay")
	}
	snap = operationSnapshot(t, s, u)
	if _, ok := snap.OperationPlan(key); ok || len(snap.Events) != 1 || len(snap.Occurrences) != 0 || len(snap.OperationExceptions) != 1 || snap.OperationExceptions[0].ReplacementID != nil {
		t.Fatalf("active replacement after delete: %+v", snap)
	}
	for _, d := range []domain.CalendarDate{today, today.AddDays(2), today.AddDays(5000)} {
		sibling, ok := snap.OperationPlan(domain.OperationKey{EventID: e.ID, OriginalDate: d})
		if !ok || sibling.Amount != e.Amount {
			t.Fatalf("lost sibling %v", d)
		}
	}
	rejectCmd(t, s, u, operationCmd(t, s, u, key, "cancel"), domain.ErrNotFound)
}

func TestOperationValidationAndScopedReplay(t *testing.T) {
	s, u := ledgerStore(t)
	other := savingsProfile(t, s, "other")
	create := newOperation(domain.EventKindIncome, 500)
	create.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	for _, owner := range []domain.User{u, other} {
		for _, c := range operationSnapshot(t, s, owner).Categories {
			if owner.ID == u.ID && c.Kind == domain.EventKindIncome {
				continue
			}
			create.Plan.CategoryID = &c.ID
			rejectCmd(t, s, u, create, domain.ErrValidation)
			break
		}
	}
	create.Plan.CategoryID = nil
	create.Fact.CountsTowardDayBudget = true
	rejectCmd(t, s, u, create, domain.ErrValidation)
	create.Fact.CountsTowardDayBudget = false
	create.Fact.EffectiveAt = ledgerNow.Add(time.Nanosecond)
	rejectCmd(t, s, u, create, domain.ErrValidation)
	create.Fact.EffectiveAt = ledgerNow
	create.Plan.Date = create.Plan.Date.AddDays(1)
	rejectCmd(t, s, u, create, domain.ErrValidation)
	create.Plan.Date = domain.DateFromTime(ledgerNow)
	calls := 0
	r, err := s.ExecuteOperation(t.Context(), u.ID, create, func() time.Time {
		calls++
		if s.db.Stats().InUse != 1 {
			t.Fatal("clock outside transaction")
		}
		return ledgerNow
	})
	if err != nil || calls != 1 {
		t.Fatalf("create: %v, %d calls", err, calls)
	}
	key, err := domain.ParseOperationKey(r.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	rejectCmd(t, s, other, operationCmd(t, s, other, key, "delete"), domain.ErrNotFound)
	if applyCmd(t, s, other, create).OperationID == r.OperationID {
		t.Fatal("cross-owner replay")
	}
	applyCmd(t, s, u, operationCmd(t, s, u, key, "delete"))
	create.Fact.EffectiveAt = ledgerNow.In(domain.Moscow)
	got, err := s.ExecuteOperation(t.Context(), u.ID, create, func() time.Time { panic("read clock for replay") })
	if err != nil || got != r {
		t.Fatalf("replay after delete: %+v %v", got, err)
	}
	create.Plan.Amount = domain.Rub(501)
	rejectCmd(t, s, u, create, domain.ErrConflict)
}

func TestOperationRollbackReservesAndAnchor(t *testing.T) {
	s, u := ledgerStore(t)
	ctx := t.Context()
	ledgerAnchor(t, s, u, 0, ledgerNow)
	if err := s.CreateOverride(ctx, legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	income := newOperation(domain.EventKindIncome, 1)
	income.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, income).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	expense := newOperation(domain.EventKindExpense, domain.MaxMoney)
	expense.Plan.Date = domain.DateFromTime(midnight)
	expense.Fact = &domain.OperationFact{EffectiveAt: midnight, CountsTowardDayBudget: true}
	if _, err = s.ExecuteOperation(ctx, u.ID, expense, func() time.Time { return midnight }); err != nil {
		t.Fatal(err)
	}
	checkEstimate(t, s, u, midnight, -domain.MaxMoney)
	for _, laterAnchor := range []bool{false, true} {
		if laterAnchor {
			ledgerAnchor(t, s, u, 30, midnight)
		}
		for _, action := range []string{"delete", "unconfirm"} {
			before := operationRows(t, s)
			cmd := operationCmd(t, s, u, key, action)
			_, err = s.ExecuteOperation(ctx, u.ID, cmd, operationNow)
			requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
			if !reflect.DeepEqual(before, operationRows(t, s)) {
				t.Fatalf("partial %s", action)
			}
		}
	}
	checkEstimate(t, s, u, midnight, 30)
}

func TestOperationDeleteBeforeAnchorPreservesDailyBudget(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 20000, ledgerNow)
	rule := legacyOneKopeckOverride(u.ID)
	rule.DailyAmount = domain.Rub(1400)
	if err := s.CreateOverride(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	expense := newOperation(domain.EventKindExpense, 200)
	expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, CountsTowardDayBudget: true}
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, expense).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	ledgerAnchor(t, s, u, 15000, ledgerNow)
	next := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	checkEstimate(t, s, u, next, 13800)
	cmd := operationCmd(t, s, u, key, "delete")
	before := operationRows(t, s)
	execSQL(t, s.db, `CREATE TRIGGER fail_receipt BEFORE INSERT ON operation_commands BEGIN SELECT RAISE(ABORT,'stop'); END`)
	if _, err = s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow); err == nil || !reflect.DeepEqual(before, operationRows(t, s)) {
		t.Fatal("partial changes after failed receipt")
	}
	execSQL(t, s.db, "DROP TRIGGER fail_receipt")
	applyCmd(t, s, u, cmd)
	checkEstimate(t, s, u, ledgerNow, 15000)
	checkEstimate(t, s, u, next, 13600)
}

func TestOperationExistingReconciliationResetsPriorReserve(t *testing.T) {
	s, u := ledgerStore(t)
	start := ledgerNow.AddDate(0, 0, -4)
	ledgerAnchor(t, s, u, 0, start)
	rule := legacyOneKopeckOverride(u.ID)
	rule.DateFrom = domain.DateFromTime(start)
	rule.DateTo = domain.DateFromTime(ledgerNow).AddDays(-1)
	rule.DailyAmount = domain.Rub(domain.MaxMoney)
	if err := s.CreateOverride(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	ledgerAnchor(t, s, u, 200, ledgerNow)
	expense := newOperation(domain.EventKindExpense, 10)
	expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, expense)
	checkEstimate(t, s, u, ledgerNow, 190)
}
