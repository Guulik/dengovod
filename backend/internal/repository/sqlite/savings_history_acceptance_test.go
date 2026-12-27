package sqlite_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

// Include the undo marker, which is not exposed by FinancialSnapshot.
type historyImage struct {
	snapshot    domain.FinancialSnapshot
	state       savings.State
	counts      ledgerCounts
	undoMarkers int
}

func (q *ledgerQA) historyImage() historyImage {
	q.t.Helper()
	db := q.inspect()
	snapshot, err := q.store.FinancialSnapshot(q.t.Context(), q.owner)
	ledgerOK(q.t, err)
	img := historyImage{snapshot: snapshot, state: q.read(), counts: q.counts(db)}
	ledgerOK(q.t, db.QueryRowContext(q.t.Context(), "SELECT count(*) FROM occurrence_unconfirmations").Scan(&img.undoMarkers))
	return img
}

func (q *ledgerQA) checkHistoryRollback(before historyImage, err error) {
	q.t.Helper()
	var detail *domain.DomainError
	if !errors.As(err, &detail) || detail.Code != "CALCULATION_OVERFLOW" {
		q.t.Errorf("expected historical overflow, got %v", err)
	}
	if after := q.historyImage(); !reflect.DeepEqual(after, before) {
		q.t.Fatalf("rollback changed financial history, balance or metadata: counts %+v -> %+v, undo markers %d -> %d", before.counts, after.counts, before.undoMarkers, after.undoMarkers)
	}
}

func (q *ledgerQA) oneOff(app *service.App, kind domain.EventKind, amount int64) domain.FinancialEvent {
	q.t.Helper()
	e, err := app.CreateEvent(q.t.Context(), domain.FinancialEvent{
		UserID: q.owner, Kind: kind, Amount: domain.Rub(amount), Necessity: domain.NecessityRequired,
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: domain.DateFromTime(q.now)},
	})
	ledgerOK(q.t, err)
	return e
}

func (q *ledgerQA) confirmNow(app *service.App, kind domain.EventKind, amount int64) domain.FinancialEvent {
	q.t.Helper()
	e := q.oneOff(app, kind, amount)
	_, err := app.ChangeOccurrence(q.t.Context(), q.owner, e.ID, e.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrenceConfirmed})
	ledgerOK(q.t, err)
	return e
}

// Reach exactly one lower bound through real postings. One more kopeck of
// expense or reserve breaks only F when G=+1, only T when G=-1.
func (q *ledgerQA) atLowerBound(app *service.App, bound string) map[uuid.UUID]int64 {
	q.t.Helper()
	a := q.goal("A")
	goals := map[uuid.UUID]int64{a: 1}
	free := int64(-domain.MaxMoney)
	if bound == "F" {
		q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 1})
		q.apply(qaAllocate(a, 1))
	} else {
		b := q.goal("B")
		q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 0})
		q.apply(savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 1})
		q.apply(savings.Command{Kind: savings.KindReturn, GoalID: b, Amount: 1})
		goals[a], goals[b] = -1, 0
		free++
	}
	q.confirmNow(app, domain.EventKindExpense, domain.MaxMoney)
	q.check(free, goals)
	return goals
}

func (q *ledgerQA) nextAnchor(goals map[uuid.UUID]int64) {
	q.t.Helper()
	q.now = domain.DateFromTime(q.now).AddDays(1).Time().UTC()
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: 100})
	q.check(100, goals)
}

func TestSavingsAcceptanceHistoricalOverrides(t *testing.T) {
	for _, bound := range []string{"F", "T"} {
		for _, op := range []string{"create", "update", "delete"} {
			t.Run(bound+"/"+op, func(t *testing.T) {
				ctx := t.Context()
				q := newLedgerQA(t)
				app := service.New(q.store)
				app.Now = q.clock
				date := domain.DateFromTime(q.now)
				day := domain.DayCostOverride{UserID: q.owner, DateFrom: date, DateTo: date, DailyAmount: domain.Rub(0)}
				var err error
				if op == "delete" {
					// Only this day has a nonzero cost. Delete the newer zero
					// override to uncover the older one, even on a later real clock.
					older := day
					older.DailyAmount = domain.Rub(1)
					_, err = app.CreateOverride(ctx, older)
					ledgerOK(t, err)
					q.now = q.now.Add(time.Millisecond)
				}
				if op != "create" {
					day, err = app.CreateOverride(ctx, day)
					ledgerOK(t, err)
				}
				goals := q.atLowerBound(app, bound)
				q.nextAnchor(goals)
				before := q.historyImage()
				day.DailyAmount = domain.Rub(1)
				switch op {
				case "create":
					_, err = app.CreateOverride(ctx, day)
				case "update":
					_, err = app.UpdateOverride(ctx, day)
				case "delete":
					err = app.DeleteOverride(ctx, q.owner, day.ID)
				}
				q.checkHistoryRollback(before, err)
			})
		}
	}
}

// Pause the real service after it samples UpdatedAt and before SQLite takes
// the writer lock. The client cannot choose an effective date for settings.
type delayedSettingsStore struct {
	*sqlite.Store
	beforeWrite func()
}

func (s delayedSettingsStore) UpdateSettings(ctx context.Context, value domain.UserSettings) error {
	s.beforeWrite()
	return s.Store.UpdateSettings(ctx, value)
}

func TestSavingsAcceptanceHistoricalBaseCost(t *testing.T) {
	for _, bound := range []string{"F", "T"} {
		t.Run(bound, func(t *testing.T) {
			ctx := t.Context()
			q := newLedgerQA(t)
			app := service.New(q.store)
			app.Now = q.clock
			goals := q.atLowerBound(app, bound)
			settings, err := app.GetSettings(ctx, q.owner)
			ledgerOK(t, err)
			settings.BaseDayCost = domain.Rub(1)
			var before historyImage
			delayed := service.New(delayedSettingsStore{openLedgerQA(t, q.path), func() {
				q.nextAnchor(goals)
				before = q.historyImage()
			}})
			delayed.Now = q.clock
			_, err = delayed.UpdateSettings(ctx, settings)
			q.checkHistoryRollback(before, err)

			// The same change submitted after midnight is legitimate and must
			// start today, without repricing the completed day.
			_, err = app.UpdateSettings(ctx, settings)
			ledgerOK(t, err)
			q.now = q.now.AddDate(0, 0, 1)
			q.check(99, goals)
		})
	}
}

func TestSavingsAcceptanceHistoricalOccurrence(t *testing.T) {
	for _, bound := range []string{"F", "T"} {
		for _, op := range []string{"confirm", "unconfirm"} {
			t.Run(bound+"/"+op, func(t *testing.T) {
				q := newLedgerQA(t)
				app := service.New(q.store)
				app.Now = q.clock
				goals := q.atLowerBound(app, bound)
				at := q.now
				var e domain.FinancialEvent
				var change domain.OccurrenceChange
				if op == "confirm" {
					e = q.oneOff(app, domain.EventKindExpense, 1)
					change = domain.OccurrenceChange{Status: domain.OccurrenceConfirmed, EffectiveAt: &at}
				} else {
					// Undoing the offsetting income leaves the extra expense.
					e = q.confirmNow(app, domain.EventKindIncome, 1)
					q.confirmNow(app, domain.EventKindExpense, 1)
					change = domain.OccurrenceChange{Status: domain.OccurrencePlanned}
				}
				q.nextAnchor(goals)
				before := q.historyImage()
				_, err := app.ChangeOccurrence(t.Context(), q.owner, e.ID, e.Recurrence.StartDate, change)
				q.checkHistoryRollback(before, err)
			})
		}
	}
}

// Removing the expense would leave F at MaxMoney, but the goal still owns
// one kopeck. Only historical capital overflows, at the following income.
func TestSavingsAcceptanceHistoricalExpenseUndo(t *testing.T) {
	q := newLedgerQA(t)
	app := service.New(q.store)
	app.Now = q.clock
	a := q.goal("A")
	goals := map[uuid.UUID]int64{a: 1}
	q.apply(savings.Command{Kind: savings.KindReconcile, Amount: domain.MaxMoney})
	q.apply(qaAllocate(a, 1))
	expense := q.confirmNow(app, domain.EventKindExpense, 1)
	q.confirmNow(app, domain.EventKindIncome, 1)
	q.check(domain.MaxMoney-1, goals)
	q.nextAnchor(goals)
	before := q.historyImage()
	_, err := app.ChangeOccurrence(t.Context(), q.owner, expense.ID, expense.Recurrence.StartDate, domain.OccurrenceChange{Status: domain.OccurrencePlanned})
	q.checkHistoryRollback(before, err)
}
