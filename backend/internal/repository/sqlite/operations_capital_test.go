package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func TestOperationGuardGoalCapitalAtMidnight(t *testing.T) {
	for _, action := range []string{"create", "confirm"} {
		t.Run(action, func(t *testing.T) {
			s, u := ledgerStore(t)
			s.now = operationNow
			ledgerAnchor(t, s, u, 0, ledgerNow)
			goal := storeSavingsGoal(t, s, u.ID, "Reserve")
			if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
				t.Fatal(err)
			}
			cmd := goalExpense(domain.MaxMoney, goal)
			if action == "confirm" {
				key := createSourceOperation(t, s, u, cmd)
				cmd = sourceCommand(t, s, u, key, "confirm")
			}
			cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
			// Free money still fits at -1, but the total would be -M-1.
			rejectSource(t, s, u, cmd, "CALCULATION_OVERFLOW")
			next := domain.DateFromTime(ledgerNow).AddDays(1).Time()
			state := storeSavingsState(t, s, u.ID, next)
			if *state.Free != -1 || state.InGoals != 0 || *state.Total != -1 {
				t.Fatalf("rejected charge affected the following day: %+v", state.Result)
			}
		})
	}
}

func TestOperationGuardCapitalOnDayCostChange(t *testing.T) {
	for _, action := range []string{"base", "create", "update", "delete", "legacy posting"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			s, u := ledgerStore(t)
			s.now = operationNow
			ledgerAnchor(t, s, u, 0, ledgerNow)
			goal := storeSavingsGoal(t, s, u.ID, "Reserve")
			cost := legacyOneKopeckOverride(u.ID)
			if action == "delete" || action == "legacy posting" {
				if err := s.CreateOverride(ctx, cost); err != nil {
					t.Fatal(err)
				}
			}
			if action == "update" || action == "delete" {
				cost = legacyOneKopeckOverride(u.ID)
				cost.DailyAmount = domain.Rub(0)
				if err := s.CreateOverride(ctx, cost); err != nil {
					t.Fatal(err)
				}
			}
			amount := int64(domain.MaxMoney)
			if action == "legacy posting" {
				amount--
			}
			cmd := goalExpense(amount, goal)
			cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
			applyCmd(t, s, u, cmd)
			var event domain.FinancialEvent
			if action == "legacy posting" {
				event = ledgerEvent(t, s, u, domain.EventKindExpense, 1)
			}
			before := sourceRows(t, s)
			var err error
			switch action {
			case "base":
				settings := operationSnapshot(t, s, u).Settings
				settings.BaseDayCost = domain.Rub(1)
				settings.UpdatedAt = ledgerNow
				err = s.UpdateSettings(ctx, settings)
			case "create":
				err = s.CreateOverride(ctx, cost)
			case "update":
				cost.DailyAmount = domain.Rub(1)
				err = s.UpdateOverride(ctx, cost)
			case "delete":
				err = s.DeleteOverride(ctx, u.ID, cost.ID)
			case "legacy posting":
				_, err = s.ChangeOccurrence(ctx, u.ID, event.ID, event.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: ledgerNow})
			}
			requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
			if !reflect.DeepEqual(before, sourceRows(t, s)) {
				t.Fatal("failed edit changed financial state")
			}
			next := domain.DateFromTime(ledgerNow).AddDays(1).Time()
			state, _, err := s.ProgressSnapshot(ctx, u.ID, func() time.Time { return next })
			if err != nil || state.Total == nil || *state.Total != -domain.MaxMoney {
				t.Fatalf("invalid progress after midnight: %+v, %v", state.Result, err)
			}
		})
	}
}

func TestOperationGuardCapitalWhenRemovingIncome(t *testing.T) {
	s, u := ledgerStore(t)
	s.now = operationNow
	ledgerAnchor(t, s, u, 0, ledgerNow)
	goal := storeSavingsGoal(t, s, u.ID, "Reserve")
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	income := newOperation(domain.EventKindIncome, 1)
	income.FundingAware = true
	income.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	key := createSourceOperation(t, s, u, income)
	expense := goalExpense(domain.MaxMoney, goal)
	expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
	applyCmd(t, s, u, expense)
	for _, action := range []string{"delete", "unconfirm"} {
		// Even when unconfirm restores an expected income, only money
		// actually received can offset the close of today's ledger.
		rejectSource(t, s, u, sourceCommand(t, s, u, key, action), "CALCULATION_OVERFLOW")
	}
	next := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	state := storeSavingsState(t, s, u.ID, next)
	if *state.Free != 0 || *state.Total != -domain.MaxMoney {
		t.Fatalf("lost boundary income: %+v", state.Result)
	}
}

func TestOperationGuardCapitalAllowsIncrementalRepair(t *testing.T) {
	s, u := ledgerStore(t)
	s.now = operationNow
	ledgerAnchor(t, s, u, 0, ledgerNow)
	goal := storeSavingsGoal(t, s, u.ID, "Reserve")
	cost := legacyOneKopeckOverride(u.ID)
	cost.DateFrom = cost.DateFrom.AddDays(1)
	cost.DateTo = cost.DateFrom
	cost.DailyAmount = domain.Rub(2)
	if err := s.CreateOverride(t.Context(), cost); err != nil {
		t.Fatal(err)
	}
	cmd := goalExpense(domain.MaxMoney, goal)
	cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
	key := createSourceOperation(t, s, u, cmd)
	// The next day's pre-existing estimate now overflows. Reducing the
	// override helps without fixing it completely. Undo completes the repair.
	s.now = func() time.Time { return cost.DateFrom.Time() }
	cost.DailyAmount = domain.Rub(1)
	if err := s.UpdateOverride(t.Context(), cost); err != nil {
		t.Fatal(err)
	}
	undo := sourceCommand(t, s, u, key, "unconfirm")
	if _, err := s.ExecuteOperation(t.Context(), u.ID, undo, s.now); err != nil {
		t.Fatal(err)
	}
	next := storeSavingsState(t, s, u.ID, cost.DateFrom.AddDays(1).Time())
	if *next.Free != -1 || *next.Total != -1 || next.InGoals != 0 {
		t.Fatalf("failed repair: %+v", next.Result)
	}
}

func TestOperationGuardCapitalConcurrentCostAndPurchase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writers.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	first.now, second.now = operationNow, operationNow
	u := savingsProfile(t, first, "concurrent")
	ledgerAnchor(t, first, u, 0, ledgerNow)
	goal := storeSavingsGoal(t, first, u.ID, "Reserve")
	cmd := goalExpense(domain.MaxMoney, goal)
	cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
	posted, changed := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := first.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
		posted <- err
	}()
	go func() { changed <- second.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)) }()
	postErr, costErr := <-posted, <-changed
	snap := operationSnapshot(t, second, u)
	next := storeSavingsState(t, first, u.ID, domain.DateFromTime(ledgerNow).AddDays(1).Time())
	if postErr == nil {
		requireSavingsCode(t, costErr, "CALCULATION_OVERFLOW")
		if len(snap.Overrides) != 0 || len(snap.Occurrences) != 1 || *next.Total != -domain.MaxMoney {
			t.Fatalf("mixed state after committed posting: %+v", next.Result)
		}
	} else {
		requireSavingsCode(t, postErr, "CALCULATION_OVERFLOW")
		if costErr != nil || len(snap.Overrides) != 1 || len(snap.Occurrences) != 0 || len(snap.PlanGoalIDs) != 0 || *next.Total != -1 {
			t.Fatalf("mixed state after committed override: %+v, %v", next.Result, costErr)
		}
	}
}
