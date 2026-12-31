package sqlite

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func rejectOperationOverflow(t *testing.T, s *Store, u domain.User, cmd domain.OperationCommand) {
	t.Helper()
	before := operationRows(t, s)
	_, err := s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	if !reflect.DeepEqual(before, operationRows(t, s)) {
		t.Fatal("overflow changed journal, revision or receipt")
	}
}

func TestOperationGuardCalendar(t *testing.T) {
	for _, offset := range []int{-5000, 0, 40, 3660} {
		day := domain.DateFromTime(ledgerNow).AddDays(offset)
		t.Run(day.String(), func(t *testing.T) {
			s, u := ledgerStore(t)
			ledgerAnchor(t, s, u, 0, ledgerNow)
			cmd := newOperation(domain.EventKindExpense, domain.MaxMoney-1)
			cmd.Plan.Date = day
			applyCmd(t, s, u, cmd)
			cmd = newOperation(domain.EventKindExpense, 1)
			cmd.Plan.Date = day
			k, err := domain.ParseOperationKey(applyCmd(t, s, u, cmd).OperationID)
			if err != nil {
				t.Fatal(err)
			}
			edit := operationCmd(t, s, u, k, "edit")
			edit.Plan = cmd.Plan
			edit.Plan.Amount = domain.Rub(2)
			rejectOperationOverflow(t, s, u, edit)
			edit.Plan.Date = domain.DateFromTime(ledgerNow).AddDays(3661)
			applyCmd(t, s, u, edit)
			edit = operationCmd(t, s, u, k, "edit")
			edit.Plan = newOperation(domain.EventKindExpense, 2).Plan
			edit.Plan.Date = day
			rejectOperationOverflow(t, s, u, edit)
		})
	}
}

func TestOperationGuardAllowsRepairOfLegacyOverflow(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, domain.MaxMoney-100, ledgerNow)
	for range 2 {
		ledgerEvent(t, s, u, domain.EventKindIncome, 200)
	}
	for _, e := range operationSnapshot(t, s, u).Events {
		key := domain.OperationKey{EventID: e.ID, OriginalDate: e.Recurrence.StartDate}
		applyCmd(t, s, u, operationCmd(t, s, u, key, "delete"))
	}
	if len(operationSnapshot(t, s, u).OperationExceptions) != 2 {
		t.Fatal("failed to repair legacy plans")
	}
}

func TestOperationGuardTodayEvenWhenNextIncomeExcludesReserve(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 0, ledgerNow)
	execSQL(t, s.db, "UPDATE settings SET horizon_policy='NEXT_INCOME'")
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	income := newOperation(domain.EventKindIncome, 1)
	income.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, income).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	expense := newOperation(domain.EventKindExpense, domain.MaxMoney)
	expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, expense)
	// The pending income is not available to cover the automatic reserve.
	applyCmd(t, s, u, newOperation(domain.EventKindIncome, 1))
	rejectOperationOverflow(t, s, u, operationCmd(t, s, u, key, "delete"))
}

func TestOperationGuardIndependentLaterSegment(t *testing.T) {
	for _, action := range []string{"delete", "unconfirm"} {
		t.Run(action, func(t *testing.T) {
			s, u := ledgerStore(t)
			day9 := ledgerNow.AddDate(0, 0, -2)
			day10 := day9.AddDate(0, 0, 1)
			ledgerAnchor(t, s, u, 100, day9)
			old := balanceEvent(t, s, u, day9, domain.EventKindExpense, 10)
			s.now = func() time.Time { return day9 }
			postBalanceEvent(t, s, old, day9)
			ledgerAnchor(t, s, u, 0, day10)
			expense := ledgerEvent(t, s, u, domain.EventKindExpense, domain.MaxMoney)
			postBalanceEvent(t, s, expense, ledgerNow)
			ledgerAnchor(t, s, u, 200, ledgerNow)
			rule := legacyOneKopeckOverride(u.ID)
			rule.DateFrom = domain.DateFromTime(day10)
			rule.DateTo = rule.DateFrom
			if err := s.CreateOverride(t.Context(), rule); err != nil {
				t.Fatal(err)
			}
			key := domain.OperationKey{EventID: old.ID, OriginalDate: old.Recurrence.StartDate}
			r := applyCmd(t, s, u, operationCmd(t, s, u, key, action))
			if r.PlanRestored != (action == "unconfirm") {
				t.Fatalf("incorrect receipt %+v", r)
			}
			checkEstimate(t, s, u, day9, 100)
			checkEstimate(t, s, u, ledgerNow, 200)
		})
	}
}

func TestOperationLegacyCategoryKeepsOwnerAndSnapshot(t *testing.T) {
	s, u := ledgerStore(t)
	other := savingsProfile(t, s, "other")
	var income, foreign uuid.UUID
	for _, c := range operationSnapshot(t, s, u).Categories {
		if c.Kind == domain.EventKindIncome {
			income = c.ID
		}
	}
	for _, c := range operationSnapshot(t, s, other).Categories {
		if c.Kind == domain.EventKindExpense {
			foreign = c.ID
		}
	}
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 1)
	e.CategoryID = &income
	if err := s.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	key := domain.OperationKey{EventID: e.ID, OriginalDate: e.Recurrence.StartDate}
	edit := operationCmd(t, s, u, key, "edit")
	edit.Plan = newOperation(domain.EventKindExpense, 2).Plan
	edit.Plan.CategoryID = &income
	rejectCmd(t, s, u, edit, domain.ErrValidation)
	confirm := operationCmd(t, s, u, key, "confirm")
	confirm.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, confirm)
	fact := operationSnapshot(t, s, u).Occurrences[0]
	if fact.Kind != e.Kind || fact.CategoryID == nil || *fact.CategoryID != income {
		t.Fatal("changed legacy category or kind")
	}
	applyCmd(t, s, u, operationCmd(t, s, u, key, "unconfirm"))
	if _, err := s.db.Exec("UPDATE financial_events SET category_id=? WHERE id=?", foreign, e.ID); err != nil {
		t.Fatal(err)
	}
	confirm = operationCmd(t, s, u, key, "confirm")
	confirm.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	_, err := s.ExecuteOperation(t.Context(), u.ID, confirm, operationNow)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("foreign category accepted: %v", err)
	}
}

func TestOperationGuardMarkedBeforeIntradayAnchor(t *testing.T) {
	s, u := ledgerStore(t)
	ctx := t.Context()
	yesterday := ledgerNow.AddDate(0, 0, -1)
	ledgerAnchor(t, s, u, 100, yesterday)
	cost := legacyOneKopeckOverride(u.ID)
	cost.DateFrom = domain.DateFromTime(yesterday)
	cost.DateTo = cost.DateFrom
	if err := s.CreateOverride(ctx, cost); err != nil {
		t.Fatal(err)
	}
	marked := newOperation(domain.EventKindExpense, 1)
	marked.Plan.Date = cost.DateFrom
	marked.Fact = &domain.OperationFact{EffectiveAt: yesterday, CountsTowardDayBudget: true}
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, marked).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	// Same timestamp, later sequence. The expense is absorbed, but its
	// budget mark is still required to keep last night's reserve at zero.
	ledgerAnchor(t, s, u, 0, yesterday)
	large := newOperation(domain.EventKindExpense, domain.MaxMoney)
	large.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, large)
	ledgerAnchor(t, s, u, 200, ledgerNow)
	checkEstimate(t, s, u, ledgerNow, 200)
	for _, action := range []string{"unconfirm", "delete"} {
		rejectOperationOverflow(t, s, u, operationCmd(t, s, u, key, action))
	}
}

func TestOperationGuardRestoreMovedPlanOnChangedDay(t *testing.T) {
	s, u := ledgerStore(t)
	today := domain.DateFromTime(ledgerNow)
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, newOperation(domain.EventKindExpense, 1)).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	edit := operationCmd(t, s, u, key, "edit")
	edit.Plan = newOperation(domain.EventKindExpense, 1).Plan
	edit.Plan.Date = today.AddDays(-2)
	applyCmd(t, s, u, edit)
	applyCmd(t, s, u, operationCmd(t, s, u, key, "cancel"))
	cmd := newOperation(domain.EventKindExpense, domain.MaxMoney)
	cmd.Plan.Date = edit.Plan.Date
	applyCmd(t, s, u, cmd)
	rejectOperationOverflow(t, s, u, operationCmd(t, s, u, key, "restore"))
}

func TestOperationGuardSparseDistantDay(t *testing.T) {
	s, u := ledgerStore(t)
	today := domain.DateFromTime(ledgerNow)
	far := today.AddDays(3660)
	var key domain.OperationKey
	for range 55 {
		e := ledgerEvent(t, s, u, domain.EventKindExpense, 1)
		interval := 1
		e.Recurrence.Type = domain.RecurrenceEveryNDays
		e.Recurrence.IntervalDays = &interval
		if err := s.UpdateEvent(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		key = domain.OperationKey{EventID: e.ID, OriginalDate: far}
	}
	execSQL(t, s.db, "UPDATE settings SET horizon_policy='CUSTOM_DATE',horizon_custom_date='2026-07-11'")
	applyCmd(t, s, u, operationCmd(t, s, u, key, "delete"))
	snap := operationSnapshot(t, s, u)
	if _, ok := snap.OperationPlan(key); ok {
		t.Fatal("distant plan not removed")
	}
	// The existing forecast exceeds the occurrence cap even after one
	// deletion. Keep individual operations accessible for further repairs.
	execSQL(t, s.db, "UPDATE settings SET horizon_custom_date='2036-07-18'")
	key.OriginalDate = far.AddDays(-1)
	applyCmd(t, s, u, operationCmd(t, s, u, key, "delete"))
}

func TestOperationGuardIndependentAfterUnchangedMarkedReserve(t *testing.T) {
	s, u := ledgerStore(t)
	day9 := ledgerNow.AddDate(0, 0, -2)
	ledgerAnchor(t, s, u, 100, day9)
	old := newOperation(domain.EventKindExpense, 10)
	old.Plan.Date = domain.DateFromTime(day9)
	old.Fact = &domain.OperationFact{EffectiveAt: day9, CountsTowardDayBudget: true}
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, old).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	ledgerAnchor(t, s, u, 0, day9.Add(time.Hour))
	expense := newOperation(domain.EventKindExpense, domain.MaxMoney)
	expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, expense)
	ledgerAnchor(t, s, u, 200, ledgerNow)
	rule := legacyOneKopeckOverride(u.ID)
	rule.DateFrom = old.Plan.Date.AddDays(1)
	rule.DateTo = rule.DateFrom
	if err = s.CreateOverride(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	applyCmd(t, s, u, operationCmd(t, s, u, key, "delete"))
	checkEstimate(t, s, u, day9, 100)
	checkEstimate(t, s, u, ledgerNow, 200)
}

func TestOperationGuardOldOverflowAndAnotherColumn(t *testing.T) {
	s, u := ledgerStore(t)
	yesterday := ledgerNow.AddDate(0, 0, -1)
	for _, at := range []time.Time{yesterday, ledgerNow} {
		balanceEvent(t, s, u, at, domain.EventKindIncome, domain.MaxMoney)
		balanceEvent(t, s, u, at, domain.EventKindIncome, 1)
	}
	balanceEvent(t, s, u, yesterday, domain.EventKindExpense, domain.MaxMoney-1)
	e := balanceEvent(t, s, u, yesterday, domain.EventKindExpense, 1)
	key := domain.OperationKey{EventID: e.ID, OriginalDate: e.Recurrence.StartDate}
	edit := operationCmd(t, s, u, key, "edit")
	edit.Plan = newOperation(domain.EventKindExpense, 2).Plan
	edit.Plan.Date = key.OriginalDate
	rejectOperationOverflow(t, s, u, edit)
}
