package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func openRangeStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func rangeStoreBefore010(t *testing.T, path string) (*Store, domain.User) {
	t.Helper()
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
	u := savingsProfile(t, old, "upgrade")
	ledgerAnchor(t, old, u, 1_000_000, ledgerNow)
	return old, u
}

func TestExpenseRangeReplayFrom009(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	old, u := rangeStoreBefore010(t, path)
	exact := goalExpense(60_000, uuid.Nil)
	exact.CommandID = uuid.MustParse("00000000-0000-4000-8000-000000000009")
	receipt := applyCmd(t, old, u, exact)
	// Pin the pre-range request independently of the current JSON encoder.
	const v9 = `{"CommandID":"00000000-0000-4000-8000-000000000009","Action":"create","Key":{"EventID":"00000000-0000-0000-0000-000000000000","OriginalDate":{"Year":0,"Month":0,"Day":0},"Legacy":false},"ExpectedVersion":"","Plan":{"Date":{"Year":2026,"Month":7,"Day":11},"Kind":"EXPENSE","Necessity":"REQUIRED","Amount":{"Amount":60000,"Currency":"RUB"},"CategoryID":null,"Comment":""},"Fact":null,"FundingAware":true}`
	var encoded string
	if err := old.db.QueryRow("SELECT canonical_request FROM operation_commands").Scan(&encoded); err != nil || encoded != v9 {
		t.Fatalf("009 request = %q, err = %v", encoded, err)
	}
	before := operationSnapshot(t, old, u)
	commands := snapshot(t, old.db, "SELECT * FROM operation_commands")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s := openRangeStore(t, path)
	if len(snapshot(t, s.db, "SELECT version FROM schema_migrations WHERE version=10")) != 1 {
		t.Fatal("missing migration 010")
	}
	if !reflect.DeepEqual(before, operationSnapshot(t, s, u)) || !reflect.DeepEqual(commands, snapshot(t, s.db, "SELECT * FROM operation_commands")) {
		t.Fatal("upgrade changed the exact plan, version or receipt")
	}
	second := newOperation(domain.EventKindExpense, 180_000)
	end, min := second.Plan.Date.AddDays(3), domain.Rub(130_000)
	second.Plan.DateTo, second.Plan.AmountMin = &end, &min
	key := createSourceOperation(t, s, u, second)
	rows := sourceRows(t, s)
	if got := applyCmd(t, s, u, exact); got != receipt || !reflect.DeepEqual(rows, sourceRows(t, s)) {
		t.Fatalf("replay changed the journal or receipt: %+v, want %+v", got, receipt)
	}
	after := operationSnapshot(t, s, u)
	plan, ok := after.OperationPlan(key)
	if len(after.Events) != 2 || !ok || plan.DateTo == nil || *plan.DateTo != end || plan.AmountMin == nil || *plan.AmountMin != min {
		t.Fatalf("expected one exact and one ranged plan, got %+v", after.Events)
	}
	exact.Plan.AmountMin = new(domain.Rub(1))
	rejectSource(t, s, u, exact, "COMMAND_ID_REUSED")
}

func TestExpenseRangeLegacyEditReceiptIsOwnerScoped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-edit.db")
	old, u := rangeStoreBefore010(t, path)
	key := createSourceOperation(t, old, u, goalExpense(60_000, uuid.Nil))
	legacy := sourceCommand(t, old, u, key, "edit")
	legacy.Plan = goalExpense(70_000, uuid.Nil).Plan
	receipt := applyCmd(t, old, u, legacy)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s := openRangeStore(t, path)
	other := savingsProfile(t, s, "other")
	edit := sourceCommand(t, s, u, key, "edit")
	edit.RangeAware = true
	edit.Plan = goalExpense(70_000, uuid.Nil).Plan
	edit.Plan.DateTo = new(edit.Plan.Date.AddDays(3))
	changed := applyCmd(t, s, u, edit)
	if changed.Version == receipt.Version {
		t.Fatal("date-only change on a migrated replacement did not advance revision")
	}

	// Same UUID and body, but no rights to read the owner's old receipt.
	rejectSource(t, s, other, legacy, "NOT_FOUND")
	rows := sourceRows(t, s)
	if got := applyCmd(t, s, u, legacy); got != receipt || !reflect.DeepEqual(rows, sourceRows(t, s)) {
		t.Fatalf("old edit reapplied or lost its receipt: %+v, want %+v", got, receipt)
	}
	legacy.CommandID, legacy.ExpectedVersion = uuid.New(), changed.Version
	rejectSource(t, s, u, legacy, "CLIENT_UPDATE_REQUIRED")
	plan, ok := operationSnapshot(t, s, u).OperationPlan(key)
	if !ok || plan.DateTo == nil || *plan.DateTo != *edit.Plan.DateTo || plan.AmountMin != nil {
		t.Fatalf("lost date range after legacy edit: %+v", plan)
	}
}

func TestExpenseRangeTwoWritersAndLostConfirmation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.db")
	a, b := openRangeStore(t, path), openRangeStore(t, path)
	u := savingsProfile(t, a, "owner")
	ledgerAnchor(t, a, u, 500_000, ledgerNow)
	goal := storeSavingsGoal(t, a, u.ID, "Reserve")
	storeSavingsCommand(t, a, u.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 300_000}}})

	// The public key points to a different date than the replacement or the payment.
	original := goalExpense(60_000, uuid.Nil)
	today := original.Plan.Date
	original.Plan.Date = today.AddDays(5)
	key := createSourceOperation(t, a, u, original)
	edit := sourceCommand(t, a, u, key, "edit")
	edit.RangeAware = true
	end, min := today.AddDays(1), domain.Rub(130_000)
	edit.Plan = goalExpense(180_000, goal).Plan
	edit.Plan.Date, edit.Plan.DateTo, edit.Plan.AmountMin = today.AddDays(-2), &end, &min
	edited := applyCmd(t, a, u, edit)
	before := operationSnapshot(t, a, u).OpenGoalPlans()
	if len(before) != 1 || before[0].OperationKey() != key || before[0].PlanDate() != edit.Plan.Date ||
		before[0].DateTo == nil || *before[0].DateTo != end || before[0].AmountMin == nil || *before[0].AmountMin != min ||
		before[0].Amount != domain.Rub(180_000) || before[0].PlannedGoalID != goal {
		t.Fatalf("replacement not persisted: %+v", before)
	}

	pay := domain.OperationCommand{Action: "confirm", Key: key, ExpectedVersion: edited.Version, FundingAware: true}
	win, lose := raceRangeConfirmations(t, a, b, u, pay, goal)
	for _, store := range []*Store{a, b} {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s := openRangeStore(t, path)
	rows := sourceRows(t, s)
	if got := applyCmd(t, s, u, win.cmd); got != win.receipt || !reflect.DeepEqual(rows, sourceRows(t, s)) {
		t.Fatalf("replay after restart changed the journal or receipt: %+v, want %+v", got, win.receipt)
	}
	rejectSource(t, s, u, lose.cmd, "STALE_VERSION")
	lose.cmd.CommandID = win.cmd.CommandID
	rejectSource(t, s, u, lose.cmd, "COMMAND_ID_REUSED")
	snap := operationSnapshot(t, s, u)
	if len(snap.Occurrences) != 1 || snap.Occurrences[0].OperationKey() != key || snap.Occurrences[0].Amount != *win.cmd.Fact.Amount ||
		snap.Occurrences[0].FundingGoalID != goal || len(snap.OpenGoalPlans()) != 0 {
		t.Fatalf("wrong payment after restart: %+v", snap.Occurrences)
	}
	paid := win.cmd.Fact.Amount.Amount
	verifySourceBalances(t, s, u, 200_000, 300_000-paid, 500_000-paid)

	// FAIL leaves earlier writes in the transaction. The store must roll back
	// removal of the payment and its source, the revision and the receipt.
	undo := sourceCommand(t, s, u, key, "unconfirm")
	execSQL(t, s.db, `CREATE TRIGGER fail_last_write AFTER INSERT ON operation_commands BEGIN SELECT RAISE(FAIL,'simulate receipt failure'); END`)
	rejectSource(t, s, u, undo, "SQL")
	execSQL(t, s.db, "DROP TRIGGER fail_last_write")
	if restored := applyCmd(t, s, u, undo); !restored.PlanRestored || applyCmd(t, s, u, undo) != restored {
		t.Fatal("retry after receipt failure did not restore the plan exactly once")
	}
	if applyCmd(t, s, u, win.cmd) != win.receipt {
		t.Fatal("payment receipt lost after undo")
	}
	snap = operationSnapshot(t, s, u)
	if len(snap.Occurrences) != 0 || !reflect.DeepEqual(before, snap.OpenGoalPlans()) {
		t.Fatalf("expected original range and no payment: %+v, %+v", snap.OpenGoalPlans(), snap.Occurrences)
	}
	verifySourceBalances(t, s, u, 200_000, 300_000, 500_000)
}

type rangeAttempt struct {
	cmd     domain.OperationCommand
	receipt domain.OperationReceipt
	err     error
}

func raceRangeConfirmations(t *testing.T, a, b *Store, u domain.User, pay domain.OperationCommand, goal uuid.UUID) (rangeAttempt, rangeAttempt) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan rangeAttempt, 2)
	for store, price := range map[*Store]int64{a: 150_000, b: 160_000} {
		cmd := pay
		cmd.CommandID = uuid.New()
		cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, Amount: new(domain.Rub(price)), GoalID: goal}
		go func() {
			<-start
			receipt, err := store.ExecuteOperation(t.Context(), u.ID, cmd, operationNow)
			results <- rangeAttempt{cmd, receipt, err}
		}()
	}
	close(start)
	win, lose := <-results, <-results
	if win.err != nil {
		win, lose = lose, win
	}
	if win.err != nil || win.receipt.OperationID != pay.Key.String() || lose.receipt != (domain.OperationReceipt{}) {
		t.Fatalf("expected one receipt: %+v, %+v", win, lose)
	}
	requireSavingsCode(t, lose.err, "STALE_VERSION")
	return win, lose
}

func TestExpenseRangeRestoreOverflow(t *testing.T) {
	today := domain.DateFromTime(ledgerNow)
	for _, tc := range []struct {
		name           string
		start          domain.CalendarDate
		legacyOverflow bool
	}{
		{"start", today, false},
		{"inside", today.AddDays(-2), false},
		{"inside_with_unrelated_overflow", today.AddDays(-2), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, u := ledgerStore(t)
			ledgerAnchor(t, s, u, 0, ledgerNow)
			end, min := today.AddDays(1), domain.Rub(1)
			expense := newOperation(domain.EventKindExpense, 2)
			expense.Plan.Date, expense.Plan.DateTo, expense.Plan.AmountMin = tc.start, &end, &min
			key := createSourceOperation(t, s, u, expense)
			applyCmd(t, s, u, operationCmd(t, s, u, key, "cancel"))
			other := createSourceOperation(t, s, u, newOperation(domain.EventKindExpense, domain.MaxMoney-1))
			if tc.legacyOverflow {
				// An existing overflow in income must not mask a new one in
				// required spending, even when the two plans started apart.
				ledgerEvent(t, s, u, domain.EventKindIncome, domain.MaxMoney)
				ledgerEvent(t, s, u, domain.EventKindIncome, 1)
			}
			rejectSource(t, s, u, operationCmd(t, s, u, key, "restore"), "CALCULATION_OVERFLOW")

			// Lower today's exact expense by one kopeck. Restoring the range
			// now fits exactly at the upper limit without charging it twice.
			edit := operationCmd(t, s, u, other, "edit")
			edit.Plan = newOperation(domain.EventKindExpense, domain.MaxMoney-2).Plan
			applyCmd(t, s, u, edit)
			restored := applyCmd(t, s, u, operationCmd(t, s, u, key, "restore"))
			if !restored.PlanRestored || len(operationSnapshot(t, s, u).Occurrences) != 0 {
				t.Fatal("failed to restore after correction")
			}
		})
	}
}
