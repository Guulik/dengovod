package sqlite

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func rejectGoalChange(t *testing.T, s *Store, owner uuid.UUID, c savings.Command, code string) {
	t.Helper()
	before := legacySavingsRows(t, s)
	c.ID, c.ExpectedVersion = uuid.New(), storeSavingsState(t, s, owner, ledgerNow).Version
	r, err := s.ApplySavings(t.Context(), owner, c, operationNow)
	if code == "NOT_FOUND" {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign %s: %v", c.Kind, err)
		}
	} else {
		requireSavingsCode(t, err, code)
	}
	if !reflect.DeepEqual(r, savings.Receipt{}) || !reflect.DeepEqual(before, legacySavingsRows(t, s)) {
		t.Fatalf("%s returned success or changed the journal on rejection", c.Kind)
	}
}

func TestSavingsManageGoalsByID(t *testing.T) {
	s, user := ledgerStore(t)
	owner := user.ID
	other := savingsProfile(t, s, "another")
	id := storeSavingsGoal(t, s, owner, "  Отпуск\u00a0")
	foreign := storeSavingsGoal(t, s, other.ID, "ОТПУСК")
	if state := storeSavingsState(t, s, owner, ledgerNow); len(state.GoalsInfo) != 1 || state.GoalsInfo[0].Name != "Отпуск" {
		t.Fatalf("normalization or scope failed: %v", state.GoalsInfo)
	}
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindCreate, Name: " отпуск "}, "GOAL_NAME_TAKEN")
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindRestore, GoalID: id}, "GOAL_ALREADY_ACTIVE")
	for _, cmd := range []savings.Command{
		{Kind: savings.KindRename, GoalID: foreign, Name: "Отпуск"},
		{Kind: savings.KindArchive, GoalID: foreign},
		{Kind: savings.KindRestore, GoalID: foreign},
	} {
		rejectGoalChange(t, s, owner, cmd, "NOT_FOUND")
	}
	dest := storeSavingsGoal(t, s, owner, "Дом")
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindMove, FromGoalID: id, ToGoalID: dest, Amount: 1})
	for _, goal := range []uuid.UUID{id, dest} {
		rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindArchive, GoalID: goal}, "GOAL_NOT_EMPTY")
	}
	// Simulate duplicate names accepted by stage 005 without touching history.
	if _, err := s.db.ExecContext(t.Context(), "UPDATE savings_pockets SET name='  дом ' WHERE user_id=? AND id=?", owner, id); err != nil {
		t.Fatal(err)
	}
	ledger := snapshot(t, s.db, "SELECT * FROM savings_transfers ORDER BY sequence")
	r := storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindRename, GoalID: dest, Name: "  Ремонт  "})
	names := map[uuid.UUID]string{}
	for _, goal := range r.State.GoalsInfo {
		names[goal.ID] = goal.Name
	}
	if names[id] != "  дом " || names[dest] != "Ремонт" || r.State.Goals[id].Balance != -1 || r.State.Goals[dest].Balance != 1 ||
		!reflect.DeepEqual(ledger, snapshot(t, s.db, "SELECT * FROM savings_transfers ORDER BY sequence")) {
		t.Fatal("rename changed history, another name or ID")
	}
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindMove, FromGoalID: dest, ToGoalID: id, Amount: 1})
	storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindArchive, GoalID: id})
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindCreate, Name: "ДОМ"}, "GOAL_NAME_TAKEN")
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindRename, GoalID: dest, Name: "ДОМ"}, "GOAL_NAME_TAKEN")
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindRename, GoalID: id, Name: "Домик"}, "GOAL_ARCHIVED")
	rejectGoalChange(t, s, owner, savings.Command{Kind: savings.KindArchive, GoalID: id}, "GOAL_ARCHIVED")
}

func TestSavingsArchiveConsidersAllOpenPlans(t *testing.T) {
	s, u := ledgerStore(t)
	id := storeSavingsGoal(t, s, u.ID, "Отпуск")
	today := domain.DateFromTime(ledgerNow)
	add := func(date domain.CalendarDate, necessity domain.EventNecessity) domain.OperationKey {
		cmd := newOperation(domain.EventKindExpense, 500)
		cmd.FundingAware = true
		cmd.Plan.GoalID, cmd.Plan.Date, cmd.Plan.Necessity = id, date, necessity
		key, err := domain.ParseOperationKey(applyCmd(t, s, u, cmd).OperationID)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	late := add(today.AddDays(-7), domain.NecessityOptional)
	far := add(today.AddDays(4000), domain.NecessityRequired)
	archive := savings.Command{Kind: savings.KindArchive, GoalID: id}
	rejectGoalChange(t, s, u.ID, archive, "GOAL_HAS_PLANS")
	state := storeSavingsState(t, s, u.ID, ledgerNow)
	if len(state.Plans) != 2 || state.Plans[0].OperationKey() != late || state.Plans[1].OperationKey() != far ||
		state.Revision != operationSnapshot(t, s, u).Revision {
		t.Fatalf("wrong archive blockers or revision: %+v", state)
	}
	del := operationCmd(t, s, u, far, "delete")
	del.FundingAware = true
	applyCmd(t, s, u, del)
	rejectGoalChange(t, s, u.ID, archive, "GOAL_HAS_PLANS")
	cancel := operationCmd(t, s, u, late, "cancel")
	cancel.FundingAware = true
	applyCmd(t, s, u, cancel)
	state = storeSavingsState(t, s, u.ID, ledgerNow)
	if len(state.Plans) != 0 || state.Goals[id].Archived {
		t.Fatal("last cancellation should allow, but never trigger, archiving")
	}
	ops := operationSnapshot(t, s, u)
	r := storeSavingsCommand(t, s, u.ID, archive)
	if !r.State.Goals[id].Archived || r.State.GoalsInfo[0].ArchivedAt == nil || !r.State.GoalsInfo[0].ArchivedAt.Equal(ledgerNow) {
		t.Fatalf("archive missing: %+v", r.State)
	}
	r = storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindRestore, GoalID: id})
	next := operationSnapshot(t, s, u)
	if r.State.Goals[id].Archived || r.State.GoalsInfo[0].ArchivedAt != nil || len(next.Occurrences) != 1 ||
		!reflect.DeepEqual(next.Occurrences, ops.Occurrences) || !reflect.DeepEqual(next.PlanGoalIDs, ops.PlanGoalIDs) ||
		len(next.Transfers) != 0 || len(storeSavingsState(t, s, u.ID, ledgerNow).Plans) != 0 {
		t.Fatal("restoring the goal changed an operation or failed to reactivate it")
	}
}

func TestSavingsManageRollbackAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "management.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	u := savingsProfile(t, s, "rename")
	id := storeSavingsGoal(t, s, u.ID, "Резерв")
	var history []savings.Receipt
	commands := []savings.Command{
		{Kind: savings.KindRename, GoalID: id, Name: " Подушка "},
		{Kind: savings.KindArchive, GoalID: id},
		{Kind: savings.KindRestore, GoalID: id},
	}
	for i := range commands {
		c := &commands[i]
		c.ID, c.ExpectedVersion = uuid.New(), storeSavingsState(t, s, u.ID, ledgerNow).Version
		before := legacySavingsRows(t, s)
		execSQL(t, s.db, `CREATE TRIGGER fail_save BEFORE UPDATE OF receipt_json ON savings_commands
 BEGIN SELECT RAISE(ABORT,'receipt failed'); END`)
		r, err := s.ApplySavings(t.Context(), u.ID, *c, operationNow)
		if err == nil || !strings.Contains(err.Error(), "receipt failed") || !reflect.DeepEqual(r, savings.Receipt{}) ||
			!reflect.DeepEqual(before, legacySavingsRows(t, s)) {
			t.Fatalf("rollback %s: %v", c.Kind, err)
		}
		execSQL(t, s.db, "DROP TRIGGER fail_save")
		r, err = s.ApplySavings(t.Context(), u.ID, *c, operationNow)
		if err != nil {
			t.Fatal(err)
		}
		history = append(history, r)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	peer, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	before := legacySavingsRows(t, peer)
	for i, c := range commands {
		r, err := peer.ApplySavings(t.Context(), u.ID, c, func() time.Time {
			t.Fatal("sampled a new time on replay")
			return time.Time{}
		})
		if err != nil || !reflect.DeepEqual(r, history[i]) {
			t.Fatalf("lost original receipt for %s: %+v, %v", c.Kind, r, err)
		}
		c.GoalID = uuid.New()
		_, err = peer.ApplySavings(t.Context(), u.ID, c, operationNow)
		requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	}
	if !reflect.DeepEqual(before, legacySavingsRows(t, peer)) {
		t.Fatal("replay changed the database")
	}
}

func TestSavingsReplayBeforeStricterNameRules(t *testing.T) {
	s, user := ledgerStore(t)
	owner := user.ID
	goal := storeSavingsGoal(t, s, owner, "Дом")
	cmd := savings.Command{ID: uuid.New(), ExpectedVersion: "before", Kind: savings.KindCreate, Name: strings.Repeat("я", 81)}
	request, err := canonicalSavingsRequest(cmd)
	if err != nil {
		t.Fatal(err)
	}
	state := storeSavingsState(t, s, owner, ledgerNow)
	// The 005 creation receipt predates read-only projections and the length limit.
	old := storedSavingsReceipt{RequestDigest: savingsRequestDigest(owner, []byte(request)), Receipt: savings.Receipt{
		CommandID: cmd.ID, Kind: cmd.Kind, CreatedGoalID: goal, State: state.ReceiptState(),
	}}
	old.State.GoalsInfo[0].Name = cmd.Name
	old.ResultDigest, err = old.resultDigest(state.Revision)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(old)
	if err != nil || strings.Contains(string(data), "HorizonDate") || strings.Contains(string(data), "Plans") || strings.Contains(string(data), "Revision") {
		t.Fatalf("changed receipt format: %s, %v", data, err)
	}
	_, err = s.db.ExecContext(t.Context(), `INSERT INTO savings_commands(user_id,command_id,kind,canonical_request,receipt_json,committed_version,created_at) VALUES(?,?,?,?,?,?,?)`, owner, cmd.ID, cmd.Kind, request, string(data), state.Revision, ledgerNow)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ApplySavings(t.Context(), owner, cmd, operationNow)
	if err != nil || !reflect.DeepEqual(old.Receipt, got) {
		t.Fatalf("legacy receipt not returned: %+v, %v", got, err)
	}
	rejectGoalChange(t, s, owner, cmd, "VALIDATION_ERROR")
}

func TestSavingsArchiveAfterClockRollback(t *testing.T) {
	s, u := ledgerStore(t)
	a := storeSavingsGoal(t, s, u.ID, "A")
	b := storeSavingsGoal(t, s, u.ID, "B")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 1})
	earlier := ledgerNow.Add(-time.Nanosecond)
	state := storeSavingsState(t, s, u.ID, earlier)
	if state.Goals[a].Balance != 0 {
		t.Fatal("earlier snapshot included subsequent posting")
	}
	before := legacySavingsRows(t, s)
	_, err := s.ApplySavings(t.Context(), u.ID, savings.Command{
		ID: uuid.New(), ExpectedVersion: state.Version, Kind: savings.KindArchive, GoalID: a,
	}, func() time.Time { return earlier })
	requireSavingsCode(t, err, "GOAL_NOT_EMPTY")
	if !reflect.DeepEqual(before, legacySavingsRows(t, s)) {
		t.Fatal("archived goal despite subsequent recorded movement")
	}
}

func TestSavingsCreateConcurrentNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent-goals.db")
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
	u := savingsProfile(t, first, "owner")
	state := storeSavingsState(t, first, u.ID, ledgerNow)
	start := make(chan struct{})
	done := make(chan error, 2)
	create := func(s *Store, name string) {
		<-start
		_, err := s.ApplySavings(t.Context(), u.ID, savings.Command{
			ID: uuid.New(), Kind: savings.KindCreate, Name: name, ExpectedVersion: state.Version,
		}, operationNow)
		done <- err
	}
	go create(first, "Отпуск")
	go create(second, " отпуск ")
	close(start)
	one, two := <-done, <-done
	if one != nil {
		one, two = two, one
	}
	if one != nil {
		t.Fatalf("both commands failed: %v and %v", one, two)
	}
	requireSavingsCode(t, two, "STALE_VERSION")
	state = storeSavingsState(t, second, u.ID, ledgerNow)
	if len(state.Goals) != 1 || len(snapshot(t, first.db, "SELECT 1 FROM savings_commands")) != 1 {
		t.Fatal("concurrent duplicate creation was committed")
	}
	rejectGoalChange(t, first, u.ID, savings.Command{Kind: savings.KindCreate, Name: "ОТПУСК"}, "GOAL_NAME_TAKEN")
}

func TestSavingsArchiveRejectsLaterPostingsEvenWhenTheyCancel(t *testing.T) {
	s, u := ledgerStore(t)
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 7, 11, hour, minute, 0, 0, domain.Moscow)
	}
	apply := func(when time.Time, cmd savings.Command) error {
		t.Helper()
		cmd.ID = uuid.New()
		cmd.ExpectedVersion = storeSavingsState(t, s, u.ID, when).Version
		_, err := s.ApplySavings(t.Context(), u.ID, cmd, func() time.Time { return when })
		return err
	}
	must := func(when time.Time, cmd savings.Command) {
		t.Helper()
		if err := apply(when, cmd); err != nil {
			t.Fatal(err)
		}
	}
	goal := storeSavingsGoal(t, s, u.ID, "A")
	unrelated := storeSavingsGoal(t, s, u.ID, "B")
	must(at(9, 0), savings.Command{Kind: savings.KindReconcile, Amount: 10000})
	must(at(11, 0), savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 10000}}})
	must(at(12, 0), savings.Command{Kind: savings.KindReturn, GoalID: goal, Amount: 10000})
	before := legacySavingsRows(t, s)
	archive := savings.Command{Kind: savings.KindArchive, GoalID: goal}
	requireSavingsCode(t, apply(at(10, 0), archive), "GOAL_NOT_EMPTY")
	if !reflect.DeepEqual(before, legacySavingsRows(t, s)) {
		t.Fatal("archive changed the ledger or committed a receipt")
	}
	must(at(10, 0), savings.Command{Kind: savings.KindArchive, GoalID: unrelated})
	state := storeSavingsState(t, s, u.ID, at(11, 30))
	if state.Goals[goal].Archived || state.Goals[goal].Balance != 10000 || !state.Goals[unrelated].Archived {
		t.Fatalf("wrong intermediate state: %+v", state.Goals)
	}
	must(at(12, 0), archive)
}

func TestSavingsArchiveRejectsLaterGoalPurchase(t *testing.T) {
	s, u := ledgerStore(t)
	goal := storeSavingsGoal(t, s, u.ID, "A")
	purchase := newOperation(domain.EventKindExpense, 1)
	purchase.FundingAware = true
	purchase.Fact = &domain.OperationFact{GoalID: goal, EffectiveAt: ledgerNow}
	applyCmd(t, s, u, purchase)
	now := ledgerNow.Add(-time.Nanosecond)
	before := storeSavingsState(t, s, u.ID, now)
	_, err := s.ApplySavings(t.Context(), u.ID, savings.Command{
		ID: uuid.New(), ExpectedVersion: before.Version, Kind: savings.KindArchive, GoalID: goal,
	}, func() time.Time { return now })
	requireSavingsCode(t, err, "GOAL_NOT_EMPTY")
	if !reflect.DeepEqual(before, storeSavingsState(t, s, u.ID, now)) {
		t.Fatal("failed archive changed state")
	}
}

func TestSavingsReconcileRejectsCapitalOverflowAtMidnight(t *testing.T) {
	s, u := ledgerStore(t)
	s.now = operationNow
	goal := storeSavingsGoal(t, s, u.ID, "A")
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 1})
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	purchase := newOperation(domain.EventKindExpense, domain.MaxMoney)
	purchase.FundingAware = true
	purchase.Fact = &domain.OperationFact{GoalID: goal, EffectiveAt: ledgerNow}
	applyCmd(t, s, u, purchase)
	before := legacySavingsRows(t, s)
	state := storeSavingsState(t, s, u.ID, ledgerNow)
	_, err := s.ApplySavings(t.Context(), u.ID, savings.Command{
		ID: uuid.New(), Kind: savings.KindReconcile, ExpectedVersion: state.Version, Amount: 0,
	}, operationNow)
	requireLegacySavingsRollback(t, s, before, err)
	midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	next := storeSavingsState(t, s, u.ID, midnight)
	if next.Total == nil || *next.Total != -domain.MaxMoney {
		t.Fatalf("expected valid lower bound after rollback, got %+v", next)
	}
}

func TestSavingsAllocateBeforeRecordedExpenseChecksMidnight(t *testing.T) {
	s, u := ledgerStore(t)
	s.now = operationNow
	goal := storeSavingsGoal(t, s, u.ID, "A")
	anchor := ledgerNow.Add(-2 * time.Hour)
	storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 1, AnchoredAt: &anchor})
	if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
		t.Fatal(err)
	}
	purchase := newOperation(domain.EventKindExpense, domain.MaxMoney)
	purchase.FundingAware = true
	purchase.Fact = &domain.OperationFact{EffectiveAt: ledgerNow}
	applyCmd(t, s, u, purchase)

	// After a clock rollback, allocating the one remaining kopeck
	// would put free funds at -MaxMoney when the expense takes effect.
	earlier := ledgerNow.Add(-time.Hour)
	before := legacySavingsRows(t, s)
	state := storeSavingsState(t, s, u.ID, earlier)
	_, err := s.ApplySavings(t.Context(), u.ID, savings.Command{
		ID: uuid.New(), Kind: savings.KindAllocate, ExpectedVersion: state.Version,
		Lines: []savings.Line{{GoalID: goal, Amount: 1}},
	}, func() time.Time { return earlier })
	requireLegacySavingsRollback(t, s, before, err)
	midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
	next := storeSavingsState(t, s, u.ID, midnight)
	if next.Free == nil || *next.Free != -domain.MaxMoney {
		t.Fatalf("expected valid lower bound after rollback, got %+v", next)
	}
}

func TestSavingsReturnBeforeRecordedReconciliationChecksMidnight(t *testing.T) {
	for _, tt := range []struct {
		name       string
		returnHour int
		anchorHour int
		purchase   int64
		reject     bool
	}{
		{"later anchor resets free funds", 10, 11, domain.MaxMoney, true},
		{"clock rolled back one day", 10 - 24, 11, domain.MaxMoney, true},
		{"one kopeck above overflow", 10, 11, domain.MaxMoney - 1, false},
		{"same instant anchor precedes return", 10, 10, domain.MaxMoney, false},
		{"no subsequent anchor", 10, 0, domain.MaxMoney, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, u := ledgerStore(t)
			s.now = operationNow
			at := func(hour int) time.Time {
				return domain.DateFromTime(ledgerNow).Time().Add(time.Duration(hour) * time.Hour)
			}
			apply := func(hour int, cmd savings.Command) (savings.Receipt, error) {
				t.Helper()
				cmd.ID = uuid.New()
				cmd.ExpectedVersion = storeSavingsState(t, s, u.ID, at(hour)).Version
				return s.ApplySavings(t.Context(), u.ID, cmd, func() time.Time { return at(hour) })
			}
			must := func(hour int, cmd savings.Command) savings.Receipt {
				t.Helper()
				r, err := apply(hour, cmd)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}

			goal := must(tt.returnHour-1, savings.Command{Kind: savings.KindCreate, Name: "A"}).CreatedGoalID
			must(tt.returnHour-1, savings.Command{Kind: savings.KindReconcile, Amount: 1})
			must(tt.returnHour-1, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: goal, Amount: 1}}})
			if err := s.CreateOverride(t.Context(), legacyOneKopeckOverride(u.ID)); err != nil {
				t.Fatal(err)
			}
			if tt.anchorHour != 0 {
				must(tt.anchorHour, savings.Command{Kind: savings.KindReconcile, Amount: 0})
			}
			purchase := goalExpense(tt.purchase, goal)
			purchase.Fact = &domain.OperationFact{GoalID: goal, EffectiveAt: at(12)}
			applyCmd(t, s, u, purchase)
			before := legacySavingsRows(t, s)
			r, err := apply(tt.returnHour, savings.Command{Kind: savings.KindReturn, GoalID: goal, Amount: 1})
			if tt.reject {
				requireLegacySavingsRollback(t, s, before, err)
				if !reflect.DeepEqual(r, savings.Receipt{}) {
					t.Fatal("failed return produced a receipt")
				}
			} else if err != nil || r.State.Free == nil || *r.State.Free != 1 || r.State.Goals[goal].Balance != 0 {
				t.Fatalf("valid return failed: %+v, %v", r.State.Result, err)
			}
			midnight := domain.DateFromTime(ledgerNow).AddDays(1).Time()
			next := storeSavingsState(t, s, u.ID, midnight)
			if next.Total == nil || *next.Total != -domain.MaxMoney {
				t.Fatalf("expected capital at lower bound, got %+v", next.Result)
			}
		})
	}
}
