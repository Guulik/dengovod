package sqlite

import (
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func agentGuard(t *testing.T, s *Store, owner uuid.UUID) repository.AgentGuard {
	t.Helper()
	id, err := s.DatasetID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return repository.AgentGuard{DatasetID: id, ExpectedVersion: storeSavingsState(t, s, owner, ledgerNow).Version, Expires: ledgerNow.Add(48 * time.Hour), Preview: true}
}

func agentRows(t *testing.T, s *Store) map[string][]string {
	t.Helper()
	rows := operationRows(t, s)
	for _, table := range []string{"savings_plan_sources", "savings_funding", "dataset_identity"} {
		rows[table] = snapshot(t, s.db, "SELECT * FROM "+table+" ORDER BY rowid")
	}
	return rows
}

func TestAgentPreviewAndExecuteAgainstOneLedger(t *testing.T) {
	ctx := t.Context()
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 10000, ledgerNow.Add(-time.Hour))
	goal := storeSavingsGoal(t, s, u.ID, "Резерв")
	guard := agentGuard(t, s, u.ID)
	cmd := savings.Command{Kind: savings.KindAllocate, ID: uuid.New(), ExpectedVersion: guard.ExpectedVersion, Lines: []savings.Line{{GoalID: goal, Amount: 3000}}}
	rows := agentRows(t, s)
	preview, err := s.AgentSavings(ctx, u.ID, cmd, guard, operationNow)
	if err != nil {
		t.Fatal(err)
	}
	if *preview.Before.Free != 10000 || *preview.After.Free != 7000 || preview.After.Goals[goal].Balance != 3000 ||
		preview.After.Revision <= preview.Before.Revision || preview.Replay || !reflect.DeepEqual(rows, agentRows(t, s)) {
		t.Fatal("allocation preview modified data or miscalculated its effect")
	}
	guard.Preview = false
	applied, err := s.AgentSavings(ctx, u.ID, cmd, guard, operationNow)
	if err != nil || !reflect.DeepEqual(preview, applied) {
		t.Fatal("different allocation", err)
	}
	if !reflect.DeepEqual(applied.After, storeSavingsState(t, s, u.ID, ledgerNow)) {
		t.Fatal("wrong persisted allocation")
	}

	guard = agentGuard(t, s, u.ID)
	operation := newOperation(domain.EventKindExpense, 600)
	operation.FundingAware = true
	operation.Plan.GoalID = goal
	operation.Fact = &domain.OperationFact{EffectiveAt: ledgerNow, GoalID: goal}
	rows = agentRows(t, s)
	preview, err = s.AgentOperation(ctx, u.ID, operation, guard, operationNow)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preview.Current, domain.EventOccurrence{}) || *preview.Before.Free != 7000 || *preview.After.Free != 7000 || preview.Before.Goals[goal].Balance != 3000 ||
		preview.After.Goals[goal].Balance != 2400 || *preview.After.Total != 9400 || !reflect.DeepEqual(rows, agentRows(t, s)) {
		t.Fatal("goal purchase was not simulated atomically")
	}
	guard.Preview = false
	applied, err = s.AgentOperation(ctx, u.ID, operation, guard, operationNow)
	if err != nil || applied.Replay || applied.OperationID == "" || !reflect.DeepEqual(preview.After.Result, applied.After.Result) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(applied.After, storeSavingsState(t, s, u.ID, ledgerNow)) {
		t.Fatal("wrong persisted purchase")
	}
	saved := agentRows(t, s)
	for _, table := range []string{"occurrence_states", "operation_commands", "savings_funding", "savings_transfers"} {
		if len(saved[table]) != 1 {
			t.Fatalf("wrong row count in %s", table)
		}
	}
	key, err := domain.ParseOperationKey(applied.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	undo := domain.OperationCommand{Action: "unconfirm", CommandID: uuid.New(), Key: key, FundingAware: true, ExpectedVersion: strconv.FormatInt(applied.After.Revision, 10)}
	guard = agentGuard(t, s, u.ID)
	preview, err = s.AgentOperation(ctx, u.ID, undo, guard, operationNow)
	if err != nil || !reflect.DeepEqual(saved, agentRows(t, s)) {
		t.Fatal("undo leaked", err)
	}
	if preview.Current.OperationKey() != key || preview.Current.Status != domain.OccurrenceConfirmed || preview.Current.FundingGoalID != goal ||
		preview.Current.Amount != domain.Rub(600) || preview.After.Goals[goal].Balance != 3000 || len(preview.After.Plans) != 1 {
		t.Fatal("wrong undo projection")
	}
	guard.Preview = false
	applied, err = s.AgentOperation(ctx, u.ID, undo, guard, operationNow)
	if err != nil || !reflect.DeepEqual(preview, applied) {
		t.Fatal("undo mismatch", err)
	}
	replay, err := s.AgentOperation(ctx, u.ID, undo, guard, operationNow)
	if err != nil || !reflect.DeepEqual(replay, repository.AgentResult{Replay: true, OperationID: applied.OperationID}) {
		t.Fatal("undo replay leaked details", err)
	}
}

func TestAgentRefusesAccessBeforeReplayAndChecksTimeBeforeCommit(t *testing.T) {
	for _, kind := range []string{"savings", "operation"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			s, u := ledgerStore(t)
			ledgerAnchor(t, s, u, 10000, ledgerNow.Add(-time.Hour))
			guard := agentGuard(t, s, u.ID)
			guard.Preview = false
			sc := savings.Command{Kind: savings.KindCreate, ID: uuid.New(), Name: "Цель", ExpectedVersion: guard.ExpectedVersion}
			oc := newOperation(domain.EventKindExpense, 500)
			run := func(g repository.AgentGuard, clock func() time.Time) (repository.AgentResult, error) {
				if kind == "savings" {
					return s.AgentSavings(ctx, u.ID, sc, g, clock)
				}
				return s.AgentOperation(ctx, u.ID, oc, g, clock)
			}
			deny := func(g repository.AgentGuard, clock func() time.Time, code string) {
				t.Helper()
				before := agentRows(t, s)
				got, err := run(g, clock)
				requireSavingsCode(t, err, code)
				if !reflect.DeepEqual(got, repository.AgentResult{}) || !reflect.DeepEqual(before, agentRows(t, s)) {
					t.Fatal("rejected call leaked data or wrote to the ledger")
				}
			}
			stale := guard
			stale.ExpectedVersion = "different"
			deny(stale, operationNow, "STALE_VERSION")
			midnight := time.Date(2026, 7, 12, 0, 0, 0, 0, domain.Moscow)
			deny(guard, func() time.Time { return midnight }, "STALE_VERSION")
			timed := func(end time.Time) func() time.Time {
				initial := true
				return func() time.Time {
					if initial {
						initial = false
						return ledgerNow
					}
					return end
				}
			}
			deny(guard, timed(guard.Expires), "PREVIEW_EXPIRED")
			deny(guard, timed(midnight), "STALE_VERSION")
			applied, err := run(guard, operationNow)
			if err != nil || applied.Replay {
				t.Fatal(err)
			}
			expired := guard
			expired.Expires = ledgerNow
			deny(expired, operationNow, "PREVIEW_EXPIRED")
			deny(guard, timed(guard.Expires), "PREVIEW_EXPIRED")
			wrong := guard
			wrong.DatasetID = uuid.New()
			deny(wrong, operationNow, "DATASET_CHANGED")
			wrong.DatasetID = uuid.Nil
			deny(wrong, operationNow, "DATASET_CHANGED")
			replay, err := run(guard, func() time.Time { return midnight })
			if err != nil || !reflect.DeepEqual(replay, repository.AgentResult{Replay: true, GoalID: applied.GoalID, OperationID: applied.OperationID}) {
				t.Fatal("replay returned stale financial state", err)
			}
			sc.Name = "Подмена"
			oc.Plan.Amount = domain.Rub(999)
			deny(guard, operationNow, "COMMAND_ID_REUSED")
		})
	}
}

func TestAgentConcurrentRetryAcrossConnectionsAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "local.db")
	open := func() *Store {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := open(), open()
	user, err := a.ProvisionUser(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	ledgerAnchor(t, a, user, 9000, ledgerNow.Add(-time.Hour))
	for _, kind := range []string{"savings", "operation"} {
		guard := agentGuard(t, a, user.ID)
		guard.Preview = false
		goal := savings.Command{ID: uuid.New(), Kind: savings.KindCreate, Name: "Запас", ExpectedVersion: guard.ExpectedVersion}
		expense := newOperation(domain.EventKindExpense, 500)
		expense.FundingAware = true
		expense.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
		run := func(s *Store) (repository.AgentResult, error) {
			if kind == "savings" {
				return s.AgentSavings(ctx, user.ID, goal, guard, operationNow)
			}
			return s.AgentOperation(ctx, user.ID, expense, guard, operationNow)
		}
		var wg sync.WaitGroup
		var got [2]repository.AgentResult
		var errs [2]error
		start := make(chan struct{})
		for i, s := range []*Store{a, b} {
			wg.Go(func() { <-start; got[i], errs[i] = run(s) })
		}
		close(start)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil || got[0].Replay == got[1].Replay {
			t.Fatal("expected one commit and one replay", errs)
		}
		if got[0].Replay {
			got[0], got[1] = got[1], got[0]
		}
		if kind == "savings" && got[0].GoalID == uuid.Nil || kind == "operation" && got[0].OperationID == "" {
			t.Fatal("missing committed identifier")
		}
		if !reflect.DeepEqual(got[1], repository.AgentResult{Replay: true, GoalID: got[0].GoalID, OperationID: got[0].OperationID}) {
			t.Fatal("replay result")
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		a, b = open(), open()
		again, err := run(a)
		if err != nil || !reflect.DeepEqual(again, got[1]) {
			t.Fatal("lost receipt after reopening", err)
		}
	}
	defer a.Close()
	defer b.Close()
	state := storeSavingsState(t, a, user.ID, ledgerNow)
	if len(state.Goals) != 1 || *state.Free != 8500 {
		t.Fatal("duplicate effect")
	}
}

func TestAgentLastWriteFailureAndInterveningChange(t *testing.T) {
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 10000, ledgerNow.Add(-time.Hour))
	ctx := t.Context()
	guard := agentGuard(t, s, u.ID)
	cmd := newOperation(domain.EventKindExpense, 500)
	cmd.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	cmd.ExpectedDatasetID = uuid.New()
	_, mismatch := s.AgentOperation(ctx, u.ID, cmd, guard, operationNow)
	requireSavingsCode(t, mismatch, "DATASET_CHANGED")
	cmd.ExpectedDatasetID = guard.DatasetID
	execSQL(t, s.db, "CREATE TRIGGER fail BEFORE INSERT ON operation_commands BEGIN SELECT RAISE(ABORT,'failure'); END")
	rows := agentRows(t, s)
	for _, preview := range []bool{true, false} {
		guard.Preview = preview
		got, err := s.AgentOperation(ctx, u.ID, cmd, guard, operationNow)
		if err == nil || !reflect.DeepEqual(got, repository.AgentResult{}) || !reflect.DeepEqual(rows, agentRows(t, s)) {
			t.Fatal("failed receipt was not rolled back")
		}
	}
	execSQL(t, s.db, "DROP TRIGGER fail")
	guard.Preview = true
	if _, err := s.AgentOperation(ctx, u.ID, cmd, guard, operationNow); err != nil {
		t.Fatal(err)
	}
	storeSavingsGoal(t, s, u.ID, "Другая цель")
	guard.Preview = false
	rows = agentRows(t, s)
	_, err := s.AgentOperation(ctx, u.ID, cmd, guard, operationNow)
	requireSavingsCode(t, err, "STALE_VERSION")
	if !reflect.DeepEqual(rows, agentRows(t, s)) {
		t.Fatal("stale command persisted")
	}
}

func TestAgentPaidRangePreviewAndWrongOwner(t *testing.T) {
	ctx := t.Context()
	s, u := ledgerStore(t)
	ledgerAnchor(t, s, u, 10000, ledgerNow.Add(-time.Hour))
	create := newOperation(domain.EventKindExpense, 1800)
	create.Plan.AmountMin = new(domain.Rub(1300))
	create.Plan.DateTo = new(create.Plan.Date.AddDays(2))
	create.RangeAware = true
	key, err := domain.ParseOperationKey(applyCmd(t, s, u, create).OperationID)
	if err != nil {
		t.Fatal(err)
	}
	confirm := operationCmd(t, s, u, key, "confirm")
	confirm.Fact = &domain.OperationFact{Amount: new(domain.Rub(1500)), EffectiveAt: ledgerNow}
	applyCmd(t, s, u, confirm)
	undo := operationCmd(t, s, u, key, "unconfirm")
	guard := agentGuard(t, s, u.ID)
	other, err := s.ProvisionUser(ctx, "unrelated")
	if err != nil {
		t.Fatal(err)
	}
	rows := agentRows(t, s)
	preview, err := s.AgentOperation(ctx, u.ID, undo, guard, operationNow)
	if err != nil {
		t.Fatal(err)
	}
	current := preview.Current
	if current.Amount != domain.Rub(1500) || current.AmountMin == nil || *current.AmountMin != domain.Rub(1300) ||
		current.PlannedAmount == nil || *current.PlannedAmount != domain.Rub(1800) || current.PlanDate() != create.Plan.Date ||
		!reflect.DeepEqual(current.DateTo, create.Plan.DateTo) {
		t.Fatal("lost planned price or actual price")
	}
	denied, err := s.AgentOperation(ctx, other.ID, undo, agentGuard(t, s, other.ID), operationNow)
	if err != domain.ErrNotFound || !reflect.DeepEqual(denied, repository.AgentResult{}) {
		t.Fatal("unrelated owner's data returned", err)
	}
	undo.ExpectedVersion = "stale"
	denied, err = s.AgentOperation(ctx, u.ID, undo, guard, operationNow)
	requireSavingsCode(t, err, "STALE_VERSION")
	if !reflect.DeepEqual(denied, repository.AgentResult{}) || !reflect.DeepEqual(rows, agentRows(t, s)) {
		t.Fatal("stale operation returned or persisted")
	}
}
