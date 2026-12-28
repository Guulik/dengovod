package sqlite_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

type ledgerQA struct {
	t     *testing.T
	path  string
	store *sqlite.Store
	owner uuid.UUID
	now   time.Time
}

func ledgerOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openLedgerQA(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(path)
	ledgerOK(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newLedgerQA(t *testing.T) *ledgerQA {
	t.Helper()
	path := filepath.Join(t.TempDir(), "qa.db")
	store := openLedgerQA(t, path)
	u, err := store.ProvisionUser(t.Context(), "savings QA")
	ledgerOK(t, err)
	return &ledgerQA{t: t, path: path, store: store, owner: u.ID, now: time.Date(2026, 7, 10, 20, 59, 59, 123456789, time.UTC)}
}

func (q *ledgerQA) clock() time.Time { return q.now }

func (q *ledgerQA) read() savings.State {
	q.t.Helper()
	state, err := q.store.SavingsState(q.t.Context(), q.owner, q.clock)
	ledgerOK(q.t, err)
	if state.Version == "" || !state.AsOf.Equal(q.now) {
		q.t.Fatal("missing version or wrong snapshot time")
	}
	return state
}

func (q *ledgerQA) prepare(c savings.Command) savings.Command {
	q.t.Helper()
	c.ID = uuid.New()
	c.ExpectedVersion = q.read().Version
	return c
}

func (q *ledgerQA) apply(c savings.Command) savings.Receipt {
	q.t.Helper()
	before := q.read()
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	c.ExpectedVersion = before.Version
	calls := 0
	r, err := q.store.ApplySavings(q.t.Context(), q.owner, c, func() time.Time { calls++; return q.now })
	ledgerOK(q.t, err)
	if calls != 1 || r.CommandID != c.ID || r.Kind != c.Kind || r.State.Version == before.Version ||
		!reflect.DeepEqual(r.Before, before.Result) || !reflect.DeepEqual(r.State, q.read().ReceiptState()) {
		q.t.Fatalf("%s: receipt differs from the before/after snapshots or wrong clock count (%d)", c.Kind, calls)
	}
	return r
}

func (q *ledgerQA) goal(name string) uuid.UUID {
	q.t.Helper()
	r := q.apply(savings.Command{Kind: savings.KindCreate, Name: name})
	if r.CreatedGoalID == uuid.Nil || len(r.Sequences) != 0 {
		q.t.Fatal("creation needs a stable goal ID without a transfer")
	}
	return r.CreatedGoalID
}

func qaAllocate(id uuid.UUID, n int64) savings.Command {
	return savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: id, Amount: n}}}
}

func (q *ledgerQA) check(free int64, goals map[uuid.UUID]int64) {
	q.t.Helper()
	s := q.read()
	var sum int64
	for id, want := range goals {
		g, ok := s.Goals[id]
		if !ok || g.Balance != want {
			q.t.Fatalf("goal missing or balance %d, want %d", g.Balance, want)
		}
		sum += want
	}
	if len(s.Goals) != len(goals) || len(s.GoalsInfo) != len(goals) || s.Free == nil || *s.Free != free ||
		s.InGoals != sum || s.Total == nil || *s.Total != free+sum || s.Expense != 0 {
		q.t.Fatalf("expected free=%d, goals=%d, total=%d without expense; got %+v", free, sum, free+sum, s.Result)
	}
}

func (q *ledgerQA) reject(c savings.Command, code string) {
	q.t.Helper()
	before := q.read()
	c = q.prepare(c)
	r, err := q.store.ApplySavings(q.t.Context(), q.owner, c, q.clock)
	var detail *domain.DomainError
	if !errors.As(err, &detail) || detail.Code != code || !reflect.DeepEqual(r, savings.Receipt{}) || !reflect.DeepEqual(q.read(), before) {
		q.t.Fatalf("%s: want %s without mutation, got %v", c.Kind, code, err)
	}
}

func (q *ledgerQA) inspect() *sql.DB {
	q.t.Helper()
	db, err := sql.Open("sqlite", q.path)
	ledgerOK(q.t, err)
	q.t.Cleanup(func() { _ = db.Close() })
	return db
}

type ledgerCounts struct{ clock, revision, commands, transfers, anchors, facts int64 }

func (q *ledgerQA) counts(db *sql.DB) ledgerCounts {
	q.t.Helper()
	var n ledgerCounts
	err := db.QueryRowContext(q.t.Context(), `SELECT (SELECT value FROM ledger_clock WHERE id=1),revision,
 (SELECT count(*) FROM savings_commands WHERE user_id=?1),
 (SELECT count(*) FROM savings_transfers WHERE user_id=?1),
 (SELECT count(*) FROM anchors WHERE user_id=?1),
 (SELECT count(*) FROM occurrence_states WHERE user_id=?1)
 FROM financial_versions WHERE user_id=?1`, q.owner).Scan(&n.clock, &n.revision, &n.commands, &n.transfers, &n.anchors, &n.facts)
	ledgerOK(q.t, err)
	return n
}

func TestSavingsAcceptanceTwoWriters(t *testing.T) {
	for _, name := range []string{"same request", "different requests"} {
		t.Run(name, func(t *testing.T) {
			q := newLedgerQA(t)
			a, b := q.goal("A"), q.goal("B")
			q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 1})
			peer := openLedgerQA(t, q.path)
			db := q.inspect()
			var left, right savings.Command
			if name == "same request" {
				q.apply(qaAllocate(a, 1))
				left = q.prepare(savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 1})
				right = left
			} else {
				left = q.prepare(qaAllocate(a, 1))
				right = q.prepare(qaAllocate(b, 1))
			}
			before := q.counts(db)
			type answer struct {
				r   savings.Receipt
				err error
			}
			var calls atomic.Int32
			start := make(chan struct{})
			replies := make(chan answer, 2)
			for i, s := range []*sqlite.Store{q.store, peer} {
				cmd := []savings.Command{left, right}[i]
				go func() {
					<-start
					r, err := s.ApplySavings(t.Context(), q.owner, cmd, func() time.Time { calls.Add(1); return q.now })
					replies <- answer{r, err}
				}()
			}
			close(start)
			first, second := <-replies, <-replies
			if first.err != nil {
				first, second = second, first
			}
			ledgerOK(t, first.err)
			if name == "same request" {
				ledgerOK(t, second.err)
				if calls.Load() != 1 || !reflect.DeepEqual(first.r, second.r) {
					t.Fatal("duplicate command did not share one time and receipt")
				}
			} else {
				var detail *domain.DomainError
				if !errors.As(second.err, &detail) || detail.Code != "STALE_VERSION" {
					t.Fatalf("expected a stale second draft, got %v", second.err)
				}
			}
			switch {
			case name == "same request":
				q.check(1, map[uuid.UUID]int64{a: 0, b: 0})
			case first.r.CommandID == left.ID:
				q.check(0, map[uuid.UUID]int64{a: 1, b: 0})
			case first.r.CommandID == right.ID:
				q.check(0, map[uuid.UUID]int64{a: 0, b: 1})
			default:
				t.Fatal("receipt belongs to neither writer")
			}
			peerState, err := peer.SavingsState(t.Context(), q.owner, q.clock)
			ledgerOK(t, err)
			if !reflect.DeepEqual(peerState.ReceiptState(), first.r.State) {
				t.Fatal("other store does not see winning receipt")
			}
			before.clock++
			before.transfers++
			before.commands++
			before.revision++
			if got := q.counts(db); got != before {
				t.Fatalf("not exactly one transfer: got %+v want %+v", got, before)
			}
		})
	}
}

func TestSavingsAcceptanceRollbackAndRetry(t *testing.T) {
	for _, tc := range []struct{ name, trigger string }{
		{"second transfer", `AFTER INSERT ON savings_transfers WHEN
 (SELECT count(*) FROM savings_transfers WHERE command_id=NEW.command_id AND user_id=NEW.user_id)=2`},
		{"receipt", `AFTER UPDATE OF receipt_json ON savings_commands WHEN NEW.receipt_json IS NOT NULL`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newLedgerQA(t)
			a, b := q.goal("A"), q.goal("B")
			q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 101})
			db := q.inspect()
			cmd := q.prepare(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 100}, {GoalID: b, Amount: 1}}})
			before := q.counts(db)
			_, err := db.ExecContext(t.Context(), "CREATE TRIGGER qa_abort "+tc.trigger+" BEGIN SELECT RAISE(ABORT,'qa injected failure'); END")
			ledgerOK(t, err)
			r, err := q.store.ApplySavings(t.Context(), q.owner, cmd, q.clock)
			if err == nil || !strings.Contains(err.Error(), "qa injected failure") || !reflect.DeepEqual(r, savings.Receipt{}) {
				t.Fatalf("expected trigger failure without a receipt, got %v", err)
			}
			ledgerOK(t, q.store.Close())
			q.store = openLedgerQA(t, q.path)
			if got := q.counts(db); got != before {
				t.Fatalf("rollback incomplete: %+v -> %+v", before, got)
			}
			q.check(101, map[uuid.UUID]int64{a: 0, b: 0})
			_, err = db.ExecContext(t.Context(), "DROP TRIGGER qa_abort")
			ledgerOK(t, err)
			r, err = q.store.ApplySavings(t.Context(), q.owner, cmd, q.clock)
			ledgerOK(t, err)
			if !reflect.DeepEqual(r.Sequences, []int64{before.clock + 1, before.clock + 2}) {
				t.Fatal("failed batch consumed ledger sequence")
			}
			q.check(0, map[uuid.UUID]int64{a: 100, b: 1})
		})
	}
}

// WAL lets another Store commit between pinning the reader's version and
// loading the balances. All fields must still describe one point in time.
func TestSavingsAcceptanceReadDuringReturn(t *testing.T) {
	q := newLedgerQA(t)
	var mode string
	ledgerOK(t, q.inspect().QueryRowContext(t.Context(), "PRAGMA journal_mode=WAL").Scan(&mode))
	if mode != "wal" {
		t.Fatalf("expected WAL, got %s", mode)
	}
	peer := openLedgerQA(t, q.path)
	a, b := q.goal("A"), q.goal("B")
	q.apply(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 1})
	cmd := q.prepare(savings.Command{Kind: savings.KindReturn, GoalID: b, Amount: 1})
	before := q.read()
	if before.Free != nil || before.Total != nil || before.InGoals != 0 || before.Goals[a].Balance != -1 || before.Goals[b].Balance != 1 {
		t.Fatal("move before the first anchor must leave free and total unknown")
	}
	calls := 0
	during, err := q.store.SavingsState(t.Context(), q.owner, func() time.Time {
		calls++
		_, err := peer.ApplySavings(t.Context(), q.owner, cmd, q.clock)
		ledgerOK(t, err)
		return q.now
	})
	ledgerOK(t, err)
	if calls != 1 || !reflect.DeepEqual(during, before) {
		t.Fatal("reader mixed versions across a concurrent return")
	}
	after := q.read()
	if after.Version == before.Version || after.Free != nil || after.Total != nil || after.InGoals != -1 || after.Goals[b].Balance != 0 {
		t.Fatal("return invented a free balance or lost the signed goal total")
	}
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 100})
	q.check(100, map[uuid.UUID]int64{a: -1, b: 0})
}

// Damage that satisfies SQL constraints must not become a new balance.
func TestSavingsAcceptanceDamagedHistory(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"amount", "UPDATE savings_transfers SET amount=49 WHERE user_id=?"},
		{"sequence", "UPDATE savings_transfers SET sequence=sequence+1 WHERE user_id=?"},
		{"missing transfer", "DELETE FROM savings_transfers WHERE user_id=?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newLedgerQA(t)
			a := q.goal("A")
			q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 100})
			q.apply(qaAllocate(a, 50))
			// A newer FREE anchor must not hide damage to the old goal leg.
			q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 60})
			q.check(60, map[uuid.UUID]int64{a: 50})
			next := q.prepare(qaAllocate(a, 1))
			db := q.inspect()
			_, err := db.ExecContext(t.Context(), tc.sql, q.owner)
			ledgerOK(t, err)
			before := q.counts(db)
			if _, err := q.store.SavingsState(t.Context(), q.owner, q.clock); err == nil {
				t.Error("state accepted a transfer inconsistent with the recorded allocation")
			}
			if _, err := q.store.ApplySavings(t.Context(), q.owner, next, q.clock); err == nil || q.counts(db) != before {
				t.Error("a new allocation was recorded on top of a damaged transfer")
			}
		})
	}
}

func TestSavingsAcceptanceDailyBudgetAndSavedReceipts(t *testing.T) {
	q := newLedgerQA(t)
	ctx := t.Context()
	settings, err := q.store.GetSettings(ctx, q.owner)
	ledgerOK(t, err)
	settings.BaseDayCost = domain.Rub(400)
	settings.UpdatedAt = q.now
	ledgerOK(t, q.store.UpdateSettings(ctx, settings))
	type savedCommand struct {
		cmd     savings.Command
		receipt savings.Receipt
	}
	var saved []savedCommand
	record := func(c savings.Command) savings.Receipt {
		t.Helper()
		c = q.prepare(c)
		r := q.apply(c)
		saved = append(saved, savedCommand{c, r})
		return r
	}
	a := record(savings.Command{Kind: savings.KindCreate, Name: "A"}).CreatedGoalID
	b := q.goal("B")
	record(savings.Command{Kind: savings.KindReconcile, Amount: 1000})

	// All postings and both reconciliations share one instant. Sequence determines
	// which free legs survive the second anchor. The marked expense still counts.
	date := domain.DateFromTime(q.now)
	for _, item := range []struct {
		kind    domain.EventKind
		amount  int64
		planned bool
	}{
		{domain.EventKindExpense, 100, false}, {domain.EventKindIncome, 200, false},
		// Neither a future bill nor a future income changes today's limit.
		{domain.EventKindExpense, 600, true}, {domain.EventKindIncome, 1000, true},
	} {
		e := domain.FinancialEvent{ID: uuid.New(), UserID: q.owner, Kind: item.kind, Amount: domain.Rub(item.amount),
			Necessity: domain.NecessityRequired, CreatedAt: q.now, UpdatedAt: q.now, Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: date}}
		if item.planned {
			e.Recurrence.StartDate = date.AddDays(2)
		}
		ledgerOK(t, q.store.CreateEvent(ctx, e))
		if item.planned {
			continue
		}
		marked := item.kind == domain.EventKindExpense
		_, err := q.store.ChangeOccurrence(ctx, q.owner, e.ID, date, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, Now: q.now, CountsTowardDayBudget: &marked})
		ledgerOK(t, err)
	}
	record(qaAllocate(a, 300))
	q.check(800, map[uuid.UUID]int64{a: 300, b: 0})
	record(savings.Command{Kind: savings.KindReconcile, Amount: 700})
	record(savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 100})
	record(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 250})
	q.check(800, map[uuid.UUID]int64{a: -50, b: 250})
	stale := q.prepare(qaAllocate(b, 501))
	ledgerOK(t, q.store.Close())
	q.now = q.now.Add(2 * time.Second)
	q.store = openLedgerQA(t, q.path)
	// The night consumes 400 - 100 once, not another full day or another expense.
	q.check(500, map[uuid.UUID]int64{a: -50, b: 250})
	db := q.inspect()
	before := q.counts(db)
	if before.facts != 2 || before.anchors != 2 || before.transfers != 3 {
		t.Fatalf("unexpected postings: %+v", before)
	}
	for _, entry := range saved {
		replay, err := q.store.ApplySavings(ctx, q.owner, entry.cmd, func() time.Time { t.Fatal("exact replay read the new day's clock"); return q.now })
		ledgerOK(t, err)
		if !reflect.DeepEqual(replay, entry.receipt) {
			t.Fatalf("%s replay changed the original receipt", entry.cmd.Kind)
		}
	}
	var detail *domain.DomainError
	_, err = q.store.ApplySavings(ctx, q.owner, stale, q.clock)
	if !errors.As(err, &detail) || detail.Code != "STALE_VERSION" {
		t.Fatalf("yesterday's draft: %v", err)
	}
	q.reject(qaAllocate(b, 501), "INSUFFICIENT_FREE")
	if after := q.counts(db); after != before {
		t.Fatalf("replay or rejection changed history: %+v -> %+v", before, after)
	}
	q.apply(qaAllocate(b, 500))
	q.check(0, map[uuid.UUID]int64{a: -50, b: 750})
}

func TestSavingsAcceptanceOwnersAndArchivedGoals(t *testing.T) {
	q := newLedgerQA(t)
	ctx := t.Context()
	other := *q
	other.store = openLedgerQA(t, q.path)
	user, err := other.store.ProvisionUser(ctx, "other owner")
	ledgerOK(t, err)
	other.owner = user.ID
	// One command UUID is valid independently for each owner.
	create := q.prepare(savings.Command{Kind: savings.KindCreate, Name: "shared name"})
	a := q.apply(create).CreatedGoalID
	b := other.apply(create).CreatedGoalID
	if a == b {
		t.Fatal("another owner's goal was returned")
	}
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 100})
	other.apply(savings.Command{Kind: savings.KindReconcile, Amount: 40})
	other.apply(qaAllocate(b, 40))
	db := q.inspect()
	before := q.counts(db)
	foreign := q.prepare(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 10}, {GoalID: b, Amount: 20}}})
	_, err = q.store.ApplySavings(ctx, q.owner, foreign, q.clock)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign line: want not found, got %v", err)
	}
	create.Name = "different"
	_, err = q.store.ApplySavings(ctx, q.owner, create, q.clock)
	var conflict *domain.DomainError
	if !errors.As(err, &conflict) || conflict.Code != "COMMAND_ID_REUSED" {
		t.Fatalf("changed body: %v", err)
	}
	if q.counts(db) != before {
		t.Fatal("foreign line or changed command left partial writes")
	}
	other.check(0, map[uuid.UUID]int64{b: 40})
	q.check(100, map[uuid.UUID]int64{a: 0})
	archived := q.goal("archived")
	_, err = db.ExecContext(ctx, "UPDATE savings_pockets SET archived_at=? WHERE user_id=? AND id=?", q.now, q.owner, archived)
	ledgerOK(t, err)
	q.reject(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: a, Amount: 1}, "VALIDATION_ERROR")
	q.reject(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: archived, Amount: 1}, "GOAL_ARCHIVED")
	q.reject(savings.Command{Kind: savings.KindMove, FromGoalID: archived, ToGoalID: a, Amount: 1}, "GOAL_ARCHIVED")
}

func TestSavingsAcceptanceSignedLimitsAndHistoricalOverflow(t *testing.T) {
	q := newLedgerQA(t)
	a, b, c := q.goal("A"), q.goal("B"), q.goal("C")
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 1})
	move := func(from, to uuid.UUID, n int64) savings.Command {
		return savings.Command{Kind: savings.KindMove, FromGoalID: from, ToGoalID: to, Amount: n}
	}
	q.apply(move(a, b, 1))
	q.apply(move(a, b, domain.MaxMoney-1))
	q.check(1, map[uuid.UUID]int64{a: -domain.MaxMoney, b: domain.MaxMoney, c: 0})
	q.reject(move(a, c, 1), "CALCULATION_OVERFLOW")
	q.reject(move(c, b, 1), "CALCULATION_OVERFLOW")
	q.reject(savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 1}, "INSUFFICIENT_GOAL")
	q.apply(move(b, a, domain.MaxMoney))
	q.apply(qaAllocate(c, 1))
	past := q.now.Add(time.Second)
	q.now = q.now.Add(2 * time.Second)
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 0})
	// The final anchor masks the overflow. Only the short interval between
	// anchors would have capital MaxMoney + 1.
	db := q.inspect()
	before := q.counts(db)
	q.reject(savings.Command{Kind: savings.KindReconcile, Amount: domain.MaxMoney, AnchoredAt: &past}, "CALCULATION_OVERFLOW")
	if q.counts(db) != before {
		t.Fatal("failed historical correction leaked an anchor or sequence")
	}
	q.check(0, map[uuid.UUID]int64{a: 0, b: 0, c: 1})
	q.reject(savings.Command{Kind: savings.KindReturn, GoalID: c, Amount: 2}, "INSUFFICIENT_GOAL")
	q.apply(savings.Command{Kind: savings.KindReturn, GoalID: c, Amount: 1})
	q.check(1, map[uuid.UUID]int64{a: 0, b: 0, c: 0})
}
