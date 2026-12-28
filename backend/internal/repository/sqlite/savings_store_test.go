package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func storeSavingsState(t *testing.T, s *Store, owner uuid.UUID, at time.Time) savings.State {
	t.Helper()
	state, err := s.SavingsState(t.Context(), owner, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func storeSavingsCommand(t *testing.T, s *Store, owner uuid.UUID, cmd savings.Command) savings.Receipt {
	t.Helper()
	cmd.ID = uuid.New()
	cmd.ExpectedVersion = storeSavingsState(t, s, owner, ledgerNow).Version
	r, err := s.ApplySavings(t.Context(), owner, cmd, func() time.Time { return ledgerNow })
	if err != nil {
		t.Fatal(err)
	}
	if r.State.Version == cmd.ExpectedVersion || !r.State.AsOf.Equal(ledgerNow) || r.Kind != cmd.Kind || r.CommandID != cmd.ID {
		t.Fatalf("unexpected receipt: %+v", r)
	}
	return r
}

func storeSavingsGoal(t *testing.T, s *Store, owner uuid.UUID, name string) uuid.UUID {
	t.Helper()
	r := storeSavingsCommand(t, s, owner, savings.Command{Kind: savings.KindCreate, Name: name})
	if goal, ok := r.State.Goals[r.CreatedGoalID]; !ok || goal != (savings.Goal{}) || r.CreatedGoalID == uuid.Nil || len(r.Sequences) != 0 {
		t.Fatalf("creation did not return an empty goal: %+v", r)
	}
	return r.CreatedGoalID
}

func requireSavingsCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *domain.DomainError
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func TestSavingsStoreAtEqualTime(t *testing.T) {
	s, user := ledgerStore(t)
	a := storeSavingsGoal(t, s, user.ID, "Аренда")
	b := storeSavingsGoal(t, s, user.ID, "Ремонт")
	execSQL(t, s.db, "UPDATE settings SET needs_balance_review=1")
	anchor := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
	if anchor.Before.Free != nil || anchor.Before.Total != nil || anchor.State.NeedsBalanceReview || *anchor.State.Free != 100 {
		t.Fatal("first anchor did not reconcile free money")
	}
	batch := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindAllocate,
		Lines: []savings.Line{{GoalID: a, Amount: 30}, {GoalID: b, Amount: 20}}})
	ret := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 5})
	move := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindMove, FromGoalID: b, ToGoalID: a, Amount: 23})
	if *batch.State.Free != 50 || *ret.State.Free != 55 || *move.State.Free != 55 ||
		move.State.Goals[a].Balance != 48 || move.State.Goals[b].Balance != -3 || *move.State.Total != 100 {
		t.Fatalf("unexpected balances after transfers: %+v", move.State)
	}
	// A later sequence absorbs the free legs only, even with an identical timestamp.
	reconciled := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReconcile, Amount: 70})
	if *reconciled.State.Free != 70 || reconciled.State.InGoals != 45 || *reconciled.State.Total != 115 ||
		!reflect.DeepEqual(reconciled.State.Goals, move.State.Goals) {
		t.Fatalf("reconciliation changed goals: %+v", reconciled.State)
	}
	past := ledgerNow.Add(-time.Nanosecond)
	late := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReconcile, Amount: 1, AnchoredAt: &past})
	if !reflect.DeepEqual(late.State.Result, reconciled.State.Result) {
		t.Fatal("past reconciliation displaced a later anchor")
	}
	if len(snapshot(t, s.db, "SELECT sequence FROM occurrence_states UNION ALL SELECT sequence FROM legacy_facts")) != 0 {
		t.Fatal("internal transfers created income or expenses")
	}
}

func TestSavingsStoreReplayAfterMidnightAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "retry.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.ProvisionUser(ctx, "retry")
	if err != nil {
		t.Fatal(err)
	}
	a := storeSavingsGoal(t, s, u.ID, "А")
	b := storeSavingsGoal(t, s, u.ID, "Б")
	anchor := storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
	at := time.Date(2026, 7, 11, 23, 59, 59, 876543210, domain.Moscow)
	cmd := savings.Command{ID: uuid.New(), ExpectedVersion: anchor.State.Version, Kind: savings.KindAllocate,
		Lines: []savings.Line{{GoalID: a, Amount: 30}, {GoalID: b, Amount: 20}}}
	calls := 0
	r, err := s.ApplySavings(ctx, u.ID, cmd, func() time.Time { calls++; return at })
	if err != nil || calls != 1 || !r.State.AsOf.Equal(at) || len(r.Sequences) != 2 || r.Sequences[1] != r.Sequences[0]+1 ||
		!reflect.DeepEqual(r.Before, anchor.State.Result) || *r.State.Free != 50 || r.State.InGoals != 50 {
		t.Fatalf("unexpected first receipt: %+v, calls=%d, err=%v", r, calls, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	later := at.Add(2 * time.Second)
	next := storeSavingsState(t, s, u.ID, later)
	if next.Version == r.State.Version || !reflect.DeepEqual(next.Result, r.State.Result) {
		t.Fatal("after reopening at midnight only the version should change")
	}
	noClock := func() time.Time { t.Fatal("retry consulted clock"); return later }
	retry, err := s.ApplySavings(ctx, u.ID, cmd, noClock)
	if err != nil || !reflect.DeepEqual(r, retry) {
		t.Fatalf("stored receipt not returned: %+v, %v", retry, err)
	}
	changed := cmd
	changed.ExpectedVersion = next.Version
	_, err = s.ApplySavings(ctx, u.ID, changed, noClock)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	changed = cmd
	changed.Lines = []savings.Line{cmd.Lines[1], cmd.Lines[0]}
	_, err = s.ApplySavings(ctx, u.ID, changed, noClock)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	changed = cmd
	changed.ID = uuid.New()
	_, err = s.ApplySavings(ctx, u.ID, changed, func() time.Time { return later })
	requireSavingsCode(t, err, "STALE_VERSION")
	if len(snapshot(t, s.db, "SELECT sequence FROM savings_transfers")) != 2 {
		t.Fatal("retry added movements")
	}
	for i, line := range cmd.Lines {
		var seq, amount int64
		var to uuid.UUID
		var effective time.Time
		err := s.db.QueryRowContext(ctx, `SELECT sequence,to_id,amount,effective_at FROM savings_transfers
 WHERE user_id=? AND command_id=? AND line_no=?`, u.ID, cmd.ID, i).Scan(&seq, &to, &amount, &effective)
		if err != nil || seq != r.Sequences[i] || to != line.GoalID || amount != line.Amount || !effective.Equal(at) {
			t.Fatalf("stored movement %d disagrees with receipt: %v", i, err)
		}
	}
}

func TestSavingsStoreRollback(t *testing.T) {
	for _, tc := range []struct{ name, trigger string }{
		{"second line", "BEFORE INSERT ON savings_transfers WHEN NEW.line_no=1 BEGIN SELECT RAISE(ABORT,'fail'); END"},
		{"projection mismatch", "AFTER INSERT ON savings_transfers WHEN NEW.line_no=1 BEGIN UPDATE savings_transfers SET amount=amount-1 WHERE sequence=NEW.sequence; END"},
		{"sequence mismatch", "AFTER INSERT ON savings_transfers WHEN NEW.line_no=1 BEGIN UPDATE savings_transfers SET sequence=sequence+1 WHERE sequence=NEW.sequence; END"},
		{"receipt", "BEFORE UPDATE ON savings_commands BEGIN SELECT RAISE(ABORT,'fail'); END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, user := ledgerStore(t)
			a := storeSavingsGoal(t, s, user.ID, "А")
			b := storeSavingsGoal(t, s, user.ID, "Б")
			anchor := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
			cmd := savings.Command{ID: uuid.New(), ExpectedVersion: anchor.State.Version, Kind: savings.KindAllocate,
				Lines: []savings.Line{{GoalID: a, Amount: 60}, {GoalID: b, Amount: 40}}}
			const clockSQL = "SELECT value FROM ledger_clock"
			before := snapshot(t, s.db, clockSQL)
			execSQL(t, s.db, "CREATE TRIGGER inject "+tc.trigger)
			clock := func() time.Time { return ledgerNow }
			if _, err := s.ApplySavings(t.Context(), user.ID, cmd, clock); err == nil {
				t.Fatal("expected injected failure")
			}
			if !reflect.DeepEqual(storeSavingsState(t, s, user.ID, ledgerNow).ReceiptState(), anchor.State) ||
				!reflect.DeepEqual(snapshot(t, s.db, clockSQL), before) ||
				len(snapshot(t, s.db, "SELECT command_id FROM savings_transfers UNION ALL SELECT command_id FROM savings_commands WHERE kind='ALLOCATE'")) != 0 {
				t.Fatal("failed command changed balances, revision, sequence, transfers or request key")
			}
			execSQL(t, s.db, "DROP TRIGGER inject")
			r, err := s.ApplySavings(t.Context(), user.ID, cmd, clock)
			if err != nil || *r.State.Free != 0 || r.State.InGoals != 100 {
				t.Fatalf("retry did not distribute the last kopeck: %+v, %v", r, err)
			}
		})
	}
}

func TestSavingsStoreConcurrentWriters(t *testing.T) {
	for _, mode := range []string{"same command", "new key", "same key different amount"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "shared.db")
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
			u, err := first.ProvisionUser(t.Context(), "concurrent")
			if err != nil {
				t.Fatal(err)
			}
			id := storeSavingsGoal(t, first, u.ID, "Резерв")
			r := storeSavingsCommand(t, first, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
			cmd := savings.Command{ID: uuid.New(), ExpectedVersion: r.State.Version, Kind: savings.KindAllocate,
				Lines: []savings.Line{{GoalID: id, Amount: 70}}}
			other := cmd
			if mode == "new key" {
				other.ID = uuid.New()
			}
			if mode == "same key different amount" {
				other.Lines = []savings.Line{{GoalID: id, Amount: 60}}
			}
			var calls atomic.Int32
			clock := func() time.Time { calls.Add(1); return ledgerNow }
			type outcome struct {
				r   savings.Receipt
				err error
			}
			start := make(chan struct{})
			done := make(chan outcome, 2)
			apply := func(s *Store, c savings.Command) {
				<-start
				r, err := s.ApplySavings(t.Context(), u.ID, c, clock)
				done <- outcome{r, err}
			}
			go apply(first, cmd)
			go apply(second, other)
			close(start)
			win, next := <-done, <-done
			if win.err != nil {
				win, next = next, win
			}
			if win.err != nil {
				t.Fatalf("neither writer succeeded: %v, %v", win.err, next.err)
			}
			switch mode {
			case "same command":
				if next.err != nil || !reflect.DeepEqual(win.r, next.r) || calls.Load() != 1 {
					t.Fatalf("copies disagree: %v, clock calls %d", next.err, calls.Load())
				}
			case "new key":
				requireSavingsCode(t, next.err, "STALE_VERSION")
			case "same key different amount":
				requireSavingsCode(t, next.err, "COMMAND_ID_REUSED")
			}
			if !reflect.DeepEqual(storeSavingsState(t, second, u.ID, ledgerNow).ReceiptState(), win.r.State) ||
				len(snapshot(t, first.db, "SELECT sequence FROM savings_transfers")) != 1 {
				t.Fatal("writers did not settle on one movement")
			}
		})
	}
}

func TestSavingsStoreOwnerAndReconciliationIdentity(t *testing.T) {
	ctx := t.Context()
	s, owner := ledgerStore(t)
	other, err := s.ProvisionUser(ctx, "another")
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	clock := func() time.Time { return ledgerNow }
	a := storeSavingsGoal(t, s, owner.ID, "Цель")
	b := storeSavingsGoal(t, s, other.ID, "Цель")
	at := ledgerNow.In(domain.Moscow)
	cmd := savings.Command{ID: id, Kind: savings.KindReconcile, Amount: 100, AnchoredAt: &at,
		ExpectedVersion: storeSavingsState(t, s, owner.ID, ledgerNow).Version}
	first, err := s.ApplySavings(ctx, owner.ID, cmd, clock)
	if err != nil {
		t.Fatal(err)
	}
	utc := at.UTC()
	cmd.AnchoredAt = &utc
	repeat, err := s.ApplySavings(ctx, owner.ID, cmd, clock)
	if err != nil || !reflect.DeepEqual(first, repeat) || at.Location() != domain.Moscow {
		t.Fatalf("same instant must replay without modifying caller's input: %v", err)
	}
	cmd.AnchoredAt = nil
	_, err = s.ApplySavings(ctx, owner.ID, cmd, clock)
	requireSavingsCode(t, err, "COMMAND_ID_REUSED")
	cmd.ExpectedVersion = storeSavingsState(t, s, other.ID, ledgerNow).Version
	cmd.Amount = 50
	second, err := s.ApplySavings(ctx, other.ID, cmd, clock)
	if err != nil || *second.State.Free != 50 || len(second.State.Goals) != 1 || second.State.GoalsInfo[0].ID != b {
		t.Fatalf("shared key leaked another owner's receipt: %v", err)
	}
	_, err = s.ApplySavings(ctx, owner.ID, savings.Command{ID: uuid.New(), ExpectedVersion: first.State.Version,
		Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 5}, {GoalID: b, Amount: 10}}}, clock)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign goal should be unavailable: %v", err)
	}
	if !reflect.DeepEqual(storeSavingsState(t, s, owner.ID, ledgerNow).ReceiptState(), first.State) ||
		!reflect.DeepEqual(storeSavingsState(t, s, other.ID, ledgerNow).ReceiptState(), second.State) {
		t.Fatal("refusal changed one of the owners")
	}
}

func TestSavingsStoreSignedBalancesAndLimits(t *testing.T) {
	s, user := ledgerStore(t)
	a := storeSavingsGoal(t, s, user.ID, "А")
	b := storeSavingsGoal(t, s, user.ID, "Б")
	c := storeSavingsGoal(t, s, user.ID, "В")
	deny := func(cmd savings.Command, want error) {
		t.Helper()
		before := storeSavingsState(t, s, user.ID, ledgerNow)
		cmd.ID = uuid.New()
		cmd.ExpectedVersion = before.Version
		_, err := s.ApplySavings(t.Context(), user.ID, cmd, func() time.Time { return ledgerNow })
		if !errors.Is(err, want) || !reflect.DeepEqual(storeSavingsState(t, s, user.ID, ledgerNow), before) {
			t.Fatalf("expected %v and no changes for %+v, got %v", want, cmd, err)
		}
	}
	deny(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 1}}}, domain.ErrAnchorRequired)
	future := ledgerNow.Add(time.Nanosecond)
	deny(savings.Command{Kind: savings.KindReconcile, AnchoredAt: &future}, domain.ErrValidation)
	for _, amount := range []int64{1, domain.MaxMoney - 1} {
		deny(savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 1}, domain.ErrConflict)
		r := storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: amount})
		if r.State.Free != nil || r.State.Total != nil || r.State.InGoals != 0 {
			t.Fatal("a move before the first anchor must leave free and total unknown")
		}
	}
	deny(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: c, Amount: 1}, domain.ErrConflict)
	deny(savings.Command{Kind: savings.KindMove, FromGoalID: c, ToGoalID: b, Amount: 1}, domain.ErrConflict)
	storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindReconcile, Amount: 101})
	deny(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: c, Amount: 102}}}, domain.ErrConflict)
	storeSavingsCommand(t, s, user.ID, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: c, Amount: 1}}})
	deny(savings.Command{Kind: savings.KindReturn, GoalID: c, Amount: 2}, domain.ErrConflict)
	deny(savings.Command{Kind: savings.KindReconcile, Amount: domain.MaxMoney}, domain.ErrConflict)
	if len(snapshot(t, s.db, "SELECT id FROM anchors")) != 1 {
		t.Fatal("failed reconciliation left an anchor")
	}
	archived := storeSavingsGoal(t, s, user.ID, "Архив")
	if _, err := s.db.ExecContext(t.Context(), "UPDATE savings_pockets SET archived_at=? WHERE user_id=? AND id=?", ledgerNow, user.ID, archived); err != nil {
		t.Fatal(err)
	}
	deny(savings.Command{Kind: savings.KindMove, FromGoalID: c, ToGoalID: archived, Amount: 1}, domain.ErrConflict)
}

func TestSavingsStoreRejectsDamagedTransfers(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"missing batch", "DELETE FROM savings_transfers"},
		{"missing last line", "DELETE FROM savings_transfers WHERE line_no=1"},
		{"additional line", `INSERT INTO savings_transfers
 SELECT user_id,command_id,2,from_id,to_id,amount,effective_at,sequence+10 FROM savings_transfers WHERE line_no=0`},
		{"wrong amount", "UPDATE savings_transfers SET amount=amount-1 WHERE line_no=1"},
		{"wrong goal", "UPDATE savings_transfers SET to_id=(SELECT to_id FROM savings_transfers WHERE line_no=0) WHERE line_no=1"},
		{"wrong time", "UPDATE savings_transfers SET effective_at='2026-07-11 12:00:01' WHERE line_no=1"},
		{"wrong sequence", "UPDATE savings_transfers SET sequence=sequence+10 WHERE line_no=1"},
		{"wrong line number", "UPDATE savings_transfers SET line_no=3 WHERE line_no=1"},
		{"wrong kind", "UPDATE savings_commands SET kind='MOVE' WHERE kind='ALLOCATE'"},
		{"wrong command", "UPDATE savings_transfers SET command_id=(SELECT command_id FROM savings_commands WHERE kind='CREATE' AND user_id=savings_transfers.user_id LIMIT 1)"},
		{"missing receipt", "UPDATE savings_commands SET committed_version=NULL,receipt_json=NULL WHERE kind='ALLOCATE'"},
		{"foreign goal", `PRAGMA foreign_keys=OFF;
 UPDATE savings_transfers SET to_id=(SELECT id FROM savings_pockets WHERE name='Other') WHERE line_no=1;
 PRAGMA foreign_keys=ON`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, u := ledgerStore(t)
			other, err := s.ProvisionUser(ctx, "other")
			if err != nil {
				t.Fatal(err)
			}
			storeSavingsGoal(t, s, other.ID, "Other")
			a := storeSavingsGoal(t, s, u.ID, "А")
			b := storeSavingsGoal(t, s, u.ID, "Б")
			storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
			r := storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindAllocate,
				Lines: []savings.Line{{GoalID: a, Amount: 30}, {GoalID: b, Amount: 20}}})
			execSQL(t, s.db, tc.sql)
			clock := func() time.Time { return ledgerNow }
			if _, err := s.SavingsState(ctx, u.ID, clock); err == nil {
				t.Fatal("damaged ledger produced a balance")
			}
			cmd := savings.Command{ID: uuid.New(), Kind: savings.KindCreate, ExpectedVersion: r.State.Version, Name: "Blocked"}
			if _, err := s.ApplySavings(ctx, u.ID, cmd, clock); err == nil {
				t.Fatal("new command accepted on damaged ledger")
			}
			if len(snapshot(t, s.db, "SELECT id FROM savings_pockets WHERE name='Blocked'")) != 0 {
				t.Fatal("failed command created a goal")
			}
			if _, err := s.SavingsState(ctx, other.ID, clock); err != nil {
				t.Fatalf("damage to unrelated profile: %v", err)
			}
		})
	}
}

func TestSavingsStoreEarlierClockChecksLaterPostings(t *testing.T) {
	s, u := ledgerStore(t)
	a := storeSavingsGoal(t, s, u.ID, "А")
	b := storeSavingsGoal(t, s, u.ID, "Б")
	r := storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: domain.MaxMoney})
	// The server clock has moved backwards. The next move fits at its own
	// instant but would overflow both goals at the already recorded posting.
	earlier := ledgerNow.Add(-time.Nanosecond)
	state := storeSavingsState(t, s, u.ID, earlier)
	if state.Goals[a].Balance != 0 || state.Goals[b].Balance != 0 || state.Version == r.State.Version {
		t.Fatal("later posting leaked into the earlier projection")
	}
	cmd := savings.Command{ID: uuid.New(), Kind: savings.KindMove, ExpectedVersion: state.Version,
		FromGoalID: a, ToGoalID: b, Amount: 1}
	_, err := s.ApplySavings(t.Context(), u.ID, cmd, func() time.Time { return earlier })
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	if !reflect.DeepEqual(storeSavingsState(t, s, u.ID, ledgerNow).ReceiptState(), r.State) {
		t.Fatal("failed movement damaged a later posting")
	}
}

func TestSavingsStoreEarlierAnchorChecksLaterIncome(t *testing.T) {
	s, u := ledgerStore(t)
	income := ledgerEvent(t, s, u, domain.EventKindIncome, domain.MaxMoney)
	if _, err := s.ChangeOccurrence(t.Context(), u.ID, income.ID, income.Recurrence.StartDate,
		domain.OccurrenceChange{Now: ledgerNow, Status: domain.OccurrenceConfirmed}); err != nil {
		t.Fatal(err)
	}
	earlier := ledgerNow.Add(-time.Nanosecond)
	state := storeSavingsState(t, s, u.ID, earlier)
	cmd := savings.Command{ID: uuid.New(), Kind: savings.KindReconcile, ExpectedVersion: state.Version, Amount: 1}
	_, err := s.ApplySavings(t.Context(), u.ID, cmd, func() time.Time { return earlier })
	requireSavingsCode(t, err, "CALCULATION_OVERFLOW")
	if len(snapshot(t, s.db, "SELECT id FROM anchors")) != 0 {
		t.Fatal("anchor that would overflow a later income was committed")
	}
}

func TestSavingsStoreLostReceiptBlocksLegacyPaths(t *testing.T) {
	for _, damaged := range []string{"receipt_json=NULL,committed_version=NULL", "committed_version=NULL", "receipt_json=NULL",
		"receipt_json=json_set(receipt_json,'$.RequestDigest','invalid')"} {
		t.Run(damaged, func(t *testing.T) {
			ctx := t.Context()
			s, u := ledgerStore(t)
			a := storeSavingsGoal(t, s, u.ID, "А")
			anchor := storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
			cmd := savings.Command{ID: uuid.New(), ExpectedVersion: anchor.State.Version,
				Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 30}}}
			clock := func() time.Time { return ledgerNow }
			if _, err := s.ApplySavings(ctx, u.ID, cmd, clock); err != nil {
				t.Fatal(err)
			}
			execSQL(t, s.db, "UPDATE savings_commands SET "+damaged+" WHERE kind='ALLOCATE'")
			if r, err := s.ApplySavings(ctx, u.ID, cmd, clock); err == nil || !reflect.DeepEqual(r, savings.Receipt{}) {
				t.Error("replay accepted incomplete receipt")
			}
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, pending := range []uuid.UUID{uuid.Nil, uuid.New()} {
				if _, err := readSavingsTransfers(ctx, tx, u.ID, pending); err == nil {
					t.Error("incomplete transfer treated as the pending write")
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if _, err := s.FinancialSnapshot(ctx, u.ID); err == nil {
				t.Error("legacy snapshot returned an incomplete command")
			}
			const revision = "SELECT revision FROM financial_versions"
			before := snapshot(t, s.db, revision)
			day := domain.DateFromTime(ledgerNow)
			err = s.CreateOverride(ctx, domain.DayCostOverride{ID: uuid.New(), UserID: u.ID,
				DateFrom: day, DateTo: day, DailyAmount: domain.Rub(1), CreatedAt: ledgerNow})
			if err == nil || !reflect.DeepEqual(before, snapshot(t, s.db, revision)) ||
				len(snapshot(t, s.db, "SELECT id FROM day_cost_overrides")) != 0 {
				t.Error("daily override did not roll back on incomplete command")
			}
		})
	}
}

func TestSavingsStoreReceiptBelongsToOwnerAndRequest(t *testing.T) {
	ctx := t.Context()
	s, u := ledgerStore(t)
	other, err := s.ProvisionUser(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return ledgerNow }
	key := uuid.New()
	create := func(owner uuid.UUID, name string) savings.Command {
		t.Helper()
		cmd := savings.Command{ID: key, Kind: savings.KindCreate, Name: name,
			ExpectedVersion: storeSavingsState(t, s, owner, ledgerNow).Version}
		if _, err := s.ApplySavings(ctx, owner, cmd, clock); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	own := create(u.ID, "Own")
	foreign := create(other.ID, "Private")
	noClock := func() time.Time { t.Fatal("replay consulted clock"); return ledgerNow }
	if _, err := s.db.ExecContext(ctx, `UPDATE savings_commands SET receipt_json=(
 SELECT receipt_json FROM savings_commands WHERE user_id=? AND command_id=?) WHERE user_id=? AND command_id=?`,
		other.ID, key, u.ID, key); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ApplySavings(ctx, u.ID, own, noClock); err == nil || !reflect.DeepEqual(r, savings.Receipt{}) {
		t.Error("replay leaked another owner's receipt")
	}
	// Moving both fields together must still fail because the owner differs.
	if _, err := s.db.ExecContext(ctx, `UPDATE savings_commands SET canonical_request=(
 SELECT canonical_request FROM savings_commands WHERE user_id=? AND command_id=?) WHERE user_id=? AND command_id=?`,
		other.ID, key, u.ID, key); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ApplySavings(ctx, u.ID, foreign, noClock); err == nil || !reflect.DeepEqual(r, savings.Receipt{}) {
		t.Error("replay leaked another owner's command after copying both fields")
	}
	foreign.Name = "Changed"
	request, err := canonicalSavingsRequest(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE savings_commands SET canonical_request=? WHERE user_id=? AND command_id=?", request, other.ID, key); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ApplySavings(ctx, other.ID, foreign, noClock); err == nil || !reflect.DeepEqual(r, savings.Receipt{}) {
		t.Error("replay returned a receipt for a different request")
	}
}

func TestSavingsStoreRejectsChangedReceiptOnReplay(t *testing.T) {
	for _, tc := range []struct{ name, update string }{
		{"free balance", "receipt_json=json_replace(receipt_json,'$.State.Free',71)"},
		{"before total", "receipt_json=json_replace(receipt_json,'$.Before.Total',99)"},
		{"revision", "committed_version=committed_version+1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, u := ledgerStore(t)
			a := storeSavingsGoal(t, s, u.ID, "А")
			anchor := storeSavingsCommand(t, s, u.ID, savings.Command{Kind: savings.KindReconcile, Amount: 100})
			cmd := savings.Command{ID: uuid.New(), Kind: savings.KindAllocate, ExpectedVersion: anchor.State.Version,
				Lines: []savings.Line{{GoalID: a, Amount: 30}}}
			clock := func() time.Time { return ledgerNow }
			r, err := s.ApplySavings(ctx, u.ID, cmd, clock)
			if err != nil || *r.State.Free != 70 || *r.Before.Total != 100 {
				t.Fatalf("unexpected allocation: %+v, %v", r, err)
			}
			const command = "SELECT receipt_json,committed_version FROM savings_commands WHERE kind='ALLOCATE'"
			original := snapshot(t, s.db, command)
			execSQL(t, s.db, "UPDATE savings_commands SET "+tc.update+" WHERE kind='ALLOCATE'")
			damaged := snapshot(t, s.db, command)
			if reflect.DeepEqual(original, damaged) || len(snapshot(t, s.db, "SELECT 1 FROM savings_commands WHERE NOT json_valid(receipt_json)")) != 0 {
				t.Fatal("test requires a changed receipt or revision and valid JSON")
			}
			noClock := func() time.Time { t.Fatal("retry consulted clock"); return ledgerNow }
			retry, err := s.ApplySavings(ctx, u.ID, cmd, noClock)
			if err == nil || !reflect.DeepEqual(retry, savings.Receipt{}) {
				t.Error("replay returned a damaged receipt")
			}
			if !reflect.DeepEqual(damaged, snapshot(t, s.db, command)) ||
				len(snapshot(t, s.db, "SELECT sequence FROM savings_transfers")) != 1 ||
				!reflect.DeepEqual(storeSavingsState(t, s, u.ID, ledgerNow).ReceiptState(), r.State) {
				t.Fatal("replay changed stored receipt, movements or owner state")
			}
		})
	}
}
