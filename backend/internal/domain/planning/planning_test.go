package planning

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

var today = domain.CalendarDate{Year: 2027, Month: 4, Day: 1}

func example(free, day int64) Snapshot {
	now := today.Time().Add(12 * time.Hour)
	return Snapshot{Now: now, Ledger: domain.FinancialSnapshot{
		Settings: domain.UserSettings{BaseDayCost: domain.Rub(day), HorizonPolicy: domain.HorizonEndOfMonth},
		Anchors:  []domain.BalanceAnchor{{AnchoredAt: today.Time(), Amount: domain.Rub(free)}},
	}}
}

func event(name string, date domain.CalendarDate, kind domain.EventKind, amount int64) domain.FinancialEvent {
	return domain.FinancialEvent{ID: uuid.New(), Kind: kind, Necessity: domain.NecessityRequired, Comment: name, Amount: domain.Rub(amount), Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: date}}
}

func calculate(t *testing.T, s Snapshot, p ...Purchase) Report {
	t.Helper()
	r, err := Calculate(t.Context(), s, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCashMatchesCalendar(t *testing.T) {
	s := example(500000, 100000)
	paid := event("paid", today, domain.EventKindExpense, 40000)
	fact := domain.PlannedOccurrence(paid, today)
	fact.Status, fact.EffectiveAt, fact.CountsTowardDayBudget = domain.OccurrenceConfirmed, &s.Now, true
	s.Ledger.Occurrences = []domain.EventOccurrence{fact}
	rangePlan := event("Warcraft", today.AddDays(-1), domain.EventKindExpense, 180000)
	rangePlan.AmountMin, rangePlan.DateTo = new(domain.Rub(130000)), new(today.AddDays(1))
	opt := event("Coffee", today.AddDays(2), domain.EventKindExpense, 20001)
	opt.Necessity = domain.NecessityOptional
	s.Ledger.Events = []domain.FinancialEvent{paid, rangePlan, opt, event("Salary", today.AddDays(3), domain.EventKindIncome, 40000000), event("Expired", today.AddDays(-1), domain.EventKindExpense, 100)}
	r := calculate(t, s)
	gap := r.Cash.FirstGap
	if *r.Free != 460000 || r.Cash.Days[0].Balance != 220000 || r.Cash.Days[1].Balance != 120000 ||
		gap == nil || gap.Date != "2027-04-03" || gap.Shortfall != 1 || *gap.Recovery != "2027-04-04" || r.Cash.Minimum.Balance != -1 || *r.Cash.End <= 0 || *r.Cash.Daily != 0 {
		t.Fatal("wrong first shortfall", gap)
	}
	if len(gap.Causes) != 2 || gap.Causes[0].Kind != "optional" || gap.Causes[1].Amount != 100000 {
		t.Fatal(gap.Causes)
	}
	in := forecast.FromSnapshot(s.Ledger, s.Now)
	in.RangeFrom, in.RangeTo = today, today.AddDays(365)
	cal, err := forecast.CalculateContext(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range cal.Days {
		if r.Cash.Days[i].Balance != d.ExpectedBalance.Amount {
			t.Fatalf("different balance on %s", d.Date)
		}
	}
}

func TestJointContributionsAndReserve(t *testing.T) {
	s := example(8000, 0)
	deadline := today.AddDays(30)
	a := Goal{ID: uuid.New(), Name: "A", Created: today, Target: new(int64(6000)), Monthly: new(int64(1500)), Deadline: &deadline}
	b := Goal{ID: uuid.New(), Name: "B", Created: today, Target: new(int64(4000)), Deadline: &deadline}
	s.Goals = []Goal{a, b, {ID: uuid.New(), Archived: true}}
	s.Ledger.Events = []domain.FinancialEvent{event("May", deadline.AddDays(1), domain.EventKindIncome, 5000)}
	r := calculate(t, s)
	g := r.Goals.FirstGap
	if !r.Goals.Complete || len(r.Goals.Items) != 2 || r.Goals.Required != 10000 || g == nil || g.Shortfall != 2000 || g.Date != "2027-05-01" || *g.Recovery != "2027-05-02" || len(g.Causes) != 2 || r.Cash.FirstGap != nil {
		t.Fatal("joint result", r.Goals, g)
	}
	s = example(4550, 0)
	s.Ledger.Overrides = []domain.DayCostOverride{{DateFrom: today, DateTo: deadline.AddDays(-1), DailyAmount: domain.Rub(150)}}
	s.Ledger.Transfers = []domain.SavingsTransfer{{FromGoalID: a.ID, ToGoalID: b.ID, Amount: 50, EffectiveAt: s.Now}}
	a.Target = new(int64(50))
	b.Target = nil
	s.Goals = []Goal{a, b}
	r = calculate(t, s)
	if r.Goals.Complete || r.Goals.Required != 100 || r.Goals.FirstGap.Shortfall != 50 || r.Goals.Items[1].Status != "missing_target" {
		t.Fatal(r.Goals)
	}
}

func TestScheduleKeepsOriginalMonthDay(t *testing.T) {
	start := domain.CalendarDate{Year: 2028, Month: 1, Day: 31}
	s := example(3, 0)
	s.Now = start.Time()
	s.Goals = []Goal{{ID: uuid.New(), Created: start, Target: new(int64(5)), Deadline: &domain.CalendarDate{Year: 2028, Month: 4, Day: 30}}}
	r := calculate(t, s)
	g := r.Goals.FirstGap
	if g.Date != "2028-03-31" || g.Shortfall != 1 || len(g.Causes) != 2 || g.Causes[1].Amount != 1 || g.Causes[1].Date != "2028-04-30" {
		t.Fatal(g)
	}
}

func TestMoveOnePurchase(t *testing.T) {
	s := example(5000, 0)
	s.Ledger.Events = []domain.FinancialEvent{event("Salary", today.AddDays(2), domain.EventKindIncome, 4000)}
	a, b := Purchase{Date: today, Amount: 3000}, Purchase{Date: today.AddDays(1), Amount: 3000}
	for _, rows := range [][]Purchase{{a, b}, {b, a}, {a, a}, {a, a, a}} {
		r := calculate(t, s, rows...)
		if *r.Cash.End != 9000 || *r.Cash.Daily != 24 || *r.Simulation.Daily != 0 {
			t.Fatal("incorrect budget")
		}
		if len(rows) == 3 {
			if r.Simulation.SafeDate != nil || r.Simulation.SafePurchaseIndex != nil {
				t.Fatal("moving one purchase cannot fix it")
			}
			continue
		}
		index := *r.Simulation.SafePurchaseIndex
		if *r.Simulation.SafeDate != "2027-04-03" || index != 1 && rows[0] == a || index != 0 && rows[0] == b {
			t.Fatal("wrong original purchase", index)
		}
		rows[index].Date = today.AddDays(2)
		if calculate(t, s, rows...).Simulation.FirstGap != nil {
			t.Fatal("suggestion still leads to a gap")
		}
	}
}

func TestGoalRunwayUnanchored(t *testing.T) {
	s := example(0, 1000)
	s.Ledger.Anchors = nil
	g := Goal{ID: uuid.New(), Created: today, Target: new(int64(10000)), Deadline: new(today.AddDays(30))}
	s.Goals = []Goal{g}
	s.Ledger.Transfers = []domain.SavingsTransfer{{ToGoalID: g.ID, Amount: 10000, EffectiveAt: s.Now}}
	p := Purchase{Date: today, Amount: 3000, GoalID: g.ID}
	r := calculate(t, s, p, p)
	run := r.Simulation.Runways[0]
	if r.Cash != nil || r.Free != nil || r.Goals.Complete || len(r.Simulation.Days) != 0 || *run.Before != 10 || *run.After != 4 || r.Simulation.Goals.Required != 6000 || r.Goals.Required != 0 {
		t.Fatal(run, r.Simulation.Goals)
	}
	p.Date = today.AddDays(31)
	later := calculate(t, s, p)
	if *later.Simulation.Runways[0].After != 10 || !reflect.DeepEqual(later.Goals, r.Goals) || later.Simulation.Goals.Required != 0 {
		t.Fatal("late purchase changed earlier outcomes")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Calculate(ctx, s, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPlanningSignedBoundaryAndMissingData(t *testing.T) {
	s := example(0, 0)
	id := uuid.New()
	s.Goals = []Goal{{ID: id, Created: today, Target: new(domain.MaxMoney), Deadline: new(today.AddDays(30))}}
	s.Ledger.Occurrences = []domain.EventOccurrence{{
		EventID: uuid.New(), FundingGoalID: id, Amount: domain.Rub(domain.MaxMoney), EffectiveAt: &s.Now,
		Kind: domain.EventKindExpense, Date: today, Status: domain.OccurrenceConfirmed,
	}}
	r := calculate(t, s)
	if r.Goals.Required != 2*domain.MaxMoney || r.Goals.FirstGap.Shortfall != 2*domain.MaxMoney || r.Cash.FirstGap != nil {
		t.Fatal("wrong wide amount", r.Goals)
	}
	s.Goals[0].Deadline = nil
	r = calculate(t, s)
	if r.Goals.Complete || r.Goals.Items[0].Status != "missing_deadline" || r.Goals.FirstGap != nil {
		t.Fatal("incomplete target treated as scheduled")
	}
	s.Goals[0].Deadline = new(today.AddDays(-1))
	s.Goals[0].Created = today.AddDays(-2)
	r = calculate(t, s)
	if r.Goals.Complete || r.Goals.Items[0].Status != "overdue" || r.Goals.FirstGap.Date != today.String() {
		t.Fatal("overdue need not shown")
	}
}

func TestPlanningLastSupportedDay(t *testing.T) {
	s := example(0, 0)
	d := domain.CalendarDate{Year: 9999, Month: 12, Day: 31}
	s.Now = d.Time()
	s.Ledger.Anchors[0].AnchoredAt = s.Now
	id := uuid.New()
	s.Goals = []Goal{{ID: id, Created: d}}
	r := calculate(t, s, Purchase{GoalID: id, Amount: 1, Date: d})
	if len(r.Cash.Days) != 1 || r.Through != d.String() || r.Simulation.Runways[0].After != nil {
		t.Fatal("unsupported dates shown")
	}
}
