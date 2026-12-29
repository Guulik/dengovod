package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func sourceCommand(t *testing.T, s *Store, u domain.User, key domain.OperationKey, action string) domain.OperationCommand {
	t.Helper()
	cmd := operationCmd(t, s, u, key, action)
	cmd.FundingAware = true
	return cmd
}

func goalExpense(amount int64, goal uuid.UUID) domain.OperationCommand {
	cmd := newOperation(domain.EventKindExpense, amount)
	cmd.FundingAware = true
	cmd.Plan.GoalID = goal
	return cmd
}

func createSourceOperation(t *testing.T, s *Store, u domain.User, cmd domain.OperationCommand) domain.OperationKey {
	t.Helper()
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, cmd).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func sourceRows(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	rows := operationRows(t, s)
	for _, table := range []string{"savings_plan_sources", "savings_funding"} {
		rows[table] = snapshot(t, s.db, "SELECT * FROM "+table+" ORDER BY rowid")
	}
	return rows
}

func rejectSource(t *testing.T, s *Store, u domain.User, cmd domain.OperationCommand, code string) {
	t.Helper()
	before := sourceRows(t, s)
	got, err := s.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
	if err == nil || got != (domain.OperationReceipt{}) || !reflect.DeepEqual(before, sourceRows(t, s)) {
		t.Fatalf("%s: rejection must roll back the whole command: %+v, %v", cmd.Action, got, err)
	}
	switch code {
	case "NOT_FOUND":
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("got %v", err)
		}
	case "SQL":
		var business *domain.DomainError
		if errors.As(err, &business) {
			t.Fatalf("wanted a SQL error, got %v", err)
		}
	default:
		requireSavingsCode(t, err, code)
	}
}

func verifySourceBalances(t *testing.T, s *Store, u domain.User, free, goals, total int64) savings.State {
	t.Helper()
	state := storeSavingsState(t, s, u.ID, ledgerNow)
	if state.Free == nil || *state.Free != free || state.InGoals != goals || state.Total == nil || *state.Total != total {
		t.Fatalf("wrong balances: %+v, want (%d,%d,%d)", state.Result, free, goals, total)
	}
	return state
}

func TestOperationSourcesArchiveCorrection(t *testing.T) {
	for _, action := range []string{"unconfirm", "delete"} {
		t.Run(action, func(t *testing.T) {
			s, u := ledgerStore(t)
			ledgerAnchor(t, s, u, 5000, ledgerNow)
			a, b := storeSavingsGoal(t, s, u.ID, "Plan"), storeSavingsGoal(t, s, u.ID, "Paid")
			storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: b, Amount: 1000}}})
			create := goalExpense(1000, a)
			create.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: b}
			execSQL(t, s.db, `CREATE TRIGGER abort_record BEFORE INSERT ON operation_commands BEGIN SELECT RAISE(ABORT,'stop'); END`)
			rejectSource(t, s, u, create, "SQL")
			execSQL(t, s.db, "DROP TRIGGER abort_record")
			key := createSourceOperation(t, s, u, create)
			verifySourceBalances(t, s, u, 4000, 0, 4000)
			for _, id := range []uuid.UUID{a, b} {
				storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindArchive, GoalID: id})
			}
			cmd := sourceCommand(t, s, u, key, action)
			rejectSource(t, s, u, cmd, "GOAL_ARCHIVED")
			cmd.RestoreArchivedGoalIDs = []uuid.UUID{b, b}
			rejectSource(t, s, u, cmd, "VALIDATION_ERROR")
			cmd.RestoreArchivedGoalIDs = []uuid.UUID{uuid.New()}
			rejectSource(t, s, u, cmd, "NOT_FOUND")
			cmd.RestoreArchivedGoalIDs = []uuid.UUID{b}
			if action == "unconfirm" {
				rejectSource(t, s, u, cmd, "GOAL_ARCHIVED")
				cmd.RestoreArchivedGoalIDs = []uuid.UUID{b, a}
			} else {
				extra := cmd
				extra.RestoreArchivedGoalIDs = []uuid.UUID{a, b}
				rejectSource(t, s, u, extra, "VALIDATION_ERROR")
			}
			execSQL(t, s.db, `CREATE TRIGGER abort_record BEFORE INSERT ON operation_commands BEGIN SELECT RAISE(ABORT,'stop'); END`)
			rejectSource(t, s, u, cmd, "SQL")
			execSQL(t, s.db, "DROP TRIGGER abort_record")
			r := applyCmd(t, s, u, cmd)
			if action == "unconfirm" {
				cmd.RestoreArchivedGoalIDs = []uuid.UUID{a, b}
			}
			if applyCmd(t, s, u, cmd) != r {
				t.Fatal("noncanonical replay")
			}
			state := verifySourceBalances(t, s, u, 4000, 1000, 5000)
			if state.Goals[b].Archived || state.Goals[b].Balance != 1000 || state.Goals[a].Archived != (action == "delete") ||
				state.Goals[a].Balance != 0 || r.PlanRestored != (action == "unconfirm") {
				t.Fatalf("wrong goal restored: %+v, %+v", state.Goals, r)
			}
			snap := operationSnapshot(t, s, u)
			plans := snap.OpenGoalPlans()
			if len(snap.Occurrences) != 0 || len(snap.Transfers) != 1 || action == "delete" && len(snap.PlanGoalIDs) != 0 ||
				action == "unconfirm" && (len(plans) != 1 || plans[0].OperationKey() != key || plans[0].PlannedGoalID != a) {
				t.Fatalf("wrong plans or postings after correction: %+v", snap)
			}
		})
	}
}

func TestOperationSourcesValidation(t *testing.T) {
	s, u := ledgerStore(t)
	other := savingsProfile(t, s, "foreign")
	foreign := storeSavingsGoal(t, s, other.ID, "foreign")
	active, archived := storeSavingsGoal(t, s, u.ID, "active"), storeSavingsGoal(t, s, u.ID, "archived")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindArchive, GoalID: archived})
	var free uuid.UUID
	if err := s.db.QueryRow("SELECT id FROM savings_pockets WHERE user_id=? AND kind='FREE'", u.ID).Scan(&free); err != nil {
		t.Fatal(err)
	}
	key := createSourceOperation(t, s, u, goalExpense(100, uuid.Nil))
	for id, code := range map[uuid.UUID]string{foreign: "NOT_FOUND", free: "NOT_FOUND", archived: "GOAL_ARCHIVED"} {
		create := goalExpense(100, id)
		rejectSource(t, s, u, create, code)
		edit := sourceCommand(t, s, u, key, "edit")
		edit.Plan = create.Plan
		rejectSource(t, s, u, edit, code)
		confirm := sourceCommand(t, s, u, key, "confirm")
		confirm.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: id}
		rejectSource(t, s, u, confirm, code)
	}
	marked := goalExpense(100, active)
	marked.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: active, CountsTowardDayBudget: true}
	rejectSource(t, s, u, marked, "VALIDATION_ERROR")
	income := goalExpense(100, active)
	income.Plan.Kind = domain.EventKindIncome
	rejectSource(t, s, u, income, "VALIDATION_ERROR")
	income.Plan.GoalID = uuid.Nil
	income.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: active}
	rejectSource(t, s, u, income, "VALIDATION_ERROR")
	legacy := newOperation(domain.EventKindExpense, 100)
	rejectSource(t, s, u, legacy, "CLIENT_UPDATE_REQUIRED")
	err := s.CreateAnchor(t.Context(), domain.BalanceAnchor{ID: uuid.New(), UserID: u.ID, Amount: domain.Rub(1), AnchoredAt: ledgerNow, CreatedAt: ledgerNow})
	requireSavingsCode(t, err, "SCOPE_REQUIRED")
	if len(operationSnapshot(t, s, u).Anchors) != 0 {
		t.Fatal("old anchor changed free funds")
	}
}

func TestOperationSourcesRetryAfterNewPayment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u := savingsProfile(t, s, "retry")
	ledgerAnchor(t, s, u, 6000, ledgerNow)
	a := storeSavingsGoal(t, s, u.ID, "Reserve")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 2000}}})
	key := createSourceOperation(t, s, u, goalExpense(1000, a))
	pay := sourceCommand(t, s, u, key, "confirm")
	pay.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: a}
	other := pay
	other.CommandID = uuid.New()
	other.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, pay)
	rejectSource(t, s, u, other, "STALE_VERSION")
	verifySourceBalances(t, s, u, 4000, 1000, 5000)
	undo := sourceCommand(t, s, u, key, "unconfirm")
	receipt := applyCmd(t, s, u, undo)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := other
	legacy.FundingAware = false
	rejectSource(t, s, u, legacy, "CLIENT_UPDATE_REQUIRED")
	rejectSource(t, s, u, other, "STALE_VERSION")
	verifySourceBalances(t, s, u, 4000, 2000, 6000)
	other.ExpectedVersion = receipt.Version
	pay.ExpectedVersion = receipt.Version
	pay.CommandID = uuid.New()
	applyCmd(t, s, u, other)
	rejectSource(t, s, u, pay, "STALE_VERSION")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if applyCmd(t, s, u, undo) != receipt {
		t.Fatal("lost undo receipt")
	}
	verifySourceBalances(t, s, u, 3000, 2000, 5000)
	snap := operationSnapshot(t, s, u)
	if len(snap.Occurrences) != 1 || snap.Occurrences[0].FundingGoalID != uuid.Nil || snap.PlanGoalIDs[key] != a {
		t.Fatalf("undo replay removed the new confirmation: %+v", snap)
	}
	pay.CommandID = other.CommandID
	rejectSource(t, s, u, pay, "COMMAND_ID_REUSED")
	again := sourceCommand(t, s, u, key, "confirm")
	again.Fact = pay.Fact
	rejectSource(t, s, u, again, "OCCURRENCE_CONFLICT")
}

func TestOperationSourcesHistoryAndDetachedPlan(t *testing.T) {
	s, u := ledgerStore(t)
	past := ledgerNow.Add(-24 * time.Hour)
	ledgerAnchor(t, s, u, 5000, past)
	a := storeSavingsGoal(t, s, u.ID, "Reserve")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 7000})
	cmd := goalExpense(1000, a)
	cmd.Fact = &domain.OperationFact{EffectiveAt: past, GoalID: a}
	key := createSourceOperation(t, s, u, cmd)
	verifySourceBalances(t, s, u, 7000, -1000, 6000)
	previous := storeSavingsState(t, s, u.ID, past)
	if *previous.Free != 5000 || previous.InGoals != -1000 || *previous.Total != 4000 {
		t.Fatal("missing historical purchase")
	}
	if err := s.DeleteEvent(t.Context(), u.ID, key.EventID); err != nil {
		t.Fatal(err)
	}
	in := forecast.FromSnapshot(operationSnapshot(t, s, u), ledgerNow)
	in.RangeFrom, in.RangeTo = domain.DateFromTime(past), domain.DateFromTime(past)
	for _, project := range []func(context.Context, forecast.Input) (forecast.Output, error){forecast.CalculateContext, forecast.OperationDays} {
		got, err := project(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		events := got.Days[0].Events
		if len(events) != 1 || !events[0].PlanMissing || events[0].PlannedGoalID != uuid.Nil || events[0].FundingGoalID != a {
			t.Fatalf("wrong detached posting: %+v", events)
		}
	}
	undo := sourceCommand(t, s, u, key, "unconfirm")
	if r := applyCmd(t, s, u, undo); r.PlanRestored || applyCmd(t, s, u, undo) != r {
		t.Fatal("detached plan restored")
	}
	verifySourceBalances(t, s, u, 7000, 0, 7000)
	after := operationSnapshot(t, s, u)
	if len(after.PlanGoalIDs)+len(after.Occurrences)+len(after.Transfers) != 0 || len(after.Anchors) != 2 {
		t.Fatal("unexpected ledger changes")
	}
}

func TestOperationSourcesMovedOccurrenceOnly(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 5000, ledgerNow)
	a := storeSavingsGoal(t, s, u.ID, "Reserve")
	e := ledgerEvent(t, s, u, domain.EventKindExpense, 100)
	step := 1
	e.Recurrence.Type, e.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, &step
	if err := s.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	today := domain.DateFromTime(ledgerNow)
	key := domain.OperationKey{EventID: e.ID, OriginalDate: today}
	distant := today.AddDays(5000)
	edit := sourceCommand(t, s, u, key, "edit")
	edit.Plan = goalExpense(200, a).Plan
	edit.Plan.Date = distant
	applyCmd(t, s, u, edit)
	check := func(status domain.OccurrenceStatus) {
		t.Helper()
		snap := operationSnapshot(t, s, u)
		in := forecast.FromSnapshot(snap, ledgerNow)
		in.RangeFrom, in.RangeTo = distant, distant
		out, err := forecast.OperationDays(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		got := out.Days[0].Events
		if len(got) != 2 || len(snap.OpenGoalPlans()) != map[domain.OccurrenceStatus]int{domain.OccurrencePlanned: 1}[status] {
			t.Fatalf("wrong moved plans: %+v", got)
		}
		for _, o := range got {
			if o.OperationKey() == key {
				if o.Status != status || o.PlannedGoalID != a || o.PlanDate() != distant || o.Amount.Amount != 200 {
					t.Fatalf("wrong replacement: %+v", o)
				}
			} else if o.Amount.Amount != 100 || o.PlannedGoalID != uuid.Nil || o.Date != distant {
				t.Fatalf("source leaked to sibling: %+v", o)
			}
		}
	}
	check(domain.OccurrencePlanned)
	applyCmd(t, s, u, sourceCommand(t, s, u, key, "cancel"))
	check(domain.OccurrenceCancelled)
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindArchive, GoalID: a})
	restore := sourceCommand(t, s, u, key, "restore")
	rejectSource(t, s, u, restore, "GOAL_ARCHIVED")
	restore.RestoreArchivedGoalIDs = []uuid.UUID{a}
	applyCmd(t, s, u, restore)
	check(domain.OccurrencePlanned)
	edit = sourceCommand(t, s, u, key, "edit")
	edit.Plan = goalExpense(200, uuid.Nil).Plan
	applyCmd(t, s, u, edit)
	snap := operationSnapshot(t, s, u)
	plan, ok := snap.OperationPlan(key)
	if !ok || plan.PlanDate() != today || len(snap.PlanGoalIDs) != 0 || plan.PlannedGoalID != uuid.Nil {
		t.Fatal("failed to switch source back to FREE")
	}
}

func TestOperationSourcesUndoOverflowRollsBackArchive(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 1, ledgerNow)
	a := storeSavingsGoal(t, s, u.ID, "Reserve")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 1}}})
	cmd := goalExpense(1, a)
	cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: a}
	key := createSourceOperation(t, s, u, cmd)
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: domain.MaxMoney})
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindArchive, GoalID: a})
	undo := sourceCommand(t, s, u, key, "unconfirm")
	undo.RestoreArchivedGoalIDs = []uuid.UUID{a}
	rejectSource(t, s, u, undo, "CALCULATION_OVERFLOW")
	verifySourceBalances(t, s, u, domain.MaxMoney, 0, domain.MaxMoney)
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindRestore, GoalID: a})
	rejectSource(t, s, u, undo, "STALE_VERSION")
}

func TestOperationSourcesConcurrentFunding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.db")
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
	u := savingsProfile(t, first, "concurrent")
	ledgerAnchor(t, first, u, 4000, ledgerNow)
	a := storeSavingsGoal(t, first, u.ID, "Reserve")
	key := createSourceOperation(t, first, u, goalExpense(1000, a))
	cmd := sourceCommand(t, first, u, key, "confirm")
	type result struct {
		goal uuid.UUID
		err  error
	}
	results := make(chan result, 2)
	for store, goal := range map[*Store]uuid.UUID{first: a, second: uuid.Nil} {
		pay := cmd
		pay.CommandID = uuid.New()
		pay.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
		go func() {
			_, err := store.ExecuteOperation(t.Context(), u.ID, pay, operationNow)
			results <- result{goal, err}
		}()
	}
	win, lose := <-results, <-results
	if win.err != nil {
		win, lose = lose, win
	}
	if win.err != nil {
		t.Fatal(win.err)
	}
	requireSavingsCode(t, lose.err, "STALE_VERSION")
	snap := operationSnapshot(t, second, u)
	if len(snap.Occurrences) != 1 || snap.Occurrences[0].FundingGoalID != win.goal {
		t.Fatalf("unexpected winner: %+v", snap.Occurrences)
	}
	if win.goal == a {
		verifySourceBalances(t, first, u, 4000, -1000, 3000)
	} else {
		verifySourceBalances(t, first, u, 3000, 0, 3000)
	}
}
