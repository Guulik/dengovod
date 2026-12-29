package forecast

import (
	"errors"
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func rangeExpense(start, end string, maxKopecks int64) domain.FinancialEvent {
	e := event(domain.EventKindExpense, domain.NecessityRequired, maxKopecks, start)
	e.DateTo = new(date(end))
	return e
}

// The recovery view must expose exactly the same operations, without
// requiring a balance projection or moving the entry to the new month.
func rangeCalendars(t *testing.T, in Input) Output {
	t.Helper()
	full, err := CalculateContext(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	only, err := OperationDays(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(only.OngoingRanges, full.OngoingRanges) || len(only.Days) != len(full.Days) {
		t.Fatalf("calendar windows disagree: %+v vs %+v", only, full)
	}
	for i, day := range full.Days {
		if !reflect.DeepEqual(day.Events, only.Days[i].Events) {
			t.Fatalf("events disagree for %v: %+v vs %+v", day.Date, day.Events, only.Days[i].Events)
		}
	}
	return full
}

func TestExpenseRangeVisibleWindowDoesNotMoveCharge(t *testing.T) {
	e := rangeExpense("2026-07-30", "2026-08-02", 180_000)
	e.AmountMin = moneyPtr(130_000)
	want := domain.PlannedOccurrence(e, date("2026-07-30"))
	for _, tc := range []struct {
		name, today, from string
		ongoing, charged  bool
	}{
		{"before start", "2026-07-29", "2026-07-29", false, true},
		{"start coincides with window", "2026-07-30", "2026-07-30", false, true},
		{"start before visible future", "2026-07-29", "2026-08-01", true, true},
		{"start in visible history", "2026-08-01", "2026-07-29", false, true},
		{"next month", "2026-08-01", "2026-08-01", true, true},
		{"last day", "2026-08-02", "2026-08-02", true, true},
		{"after end", "2026-08-03", "2026-08-03", false, false},
		{"past intersection", "2026-08-03", "2026-08-01", true, false},
		{"visible after end", "2026-08-01", "2026-08-03", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput(tc.today+"T12:00:00Z", "2026-07-28T08:00:00Z", 1_000_000, 0, domain.HorizonCustomDate, "2026-08-04")
			in.RangeFrom, in.RangeTo = date(tc.from), date("2026-08-04")
			in.Events = []domain.FinancialEvent{e}
			out := rangeCalendars(t, in)
			var required int64
			if tc.charged {
				required = 180_000
			}
			if s := out.Summary; s.CurrentBalance.Amount != 1_000_000 || s.MoneyForLife.Amount != 1_000_000-required || s.RequiredRemaining.Amount != required {
				t.Fatalf("summary: %+v", s)
			}
			if tc.ongoing {
				if !reflect.DeepEqual(out.OngoingRanges, []domain.EventOccurrence{want}) {
					t.Fatalf("lost range: %+v", out.OngoingRanges)
				}
			} else if len(out.OngoingRanges) != 0 {
				t.Fatalf("unexpected range: %+v", out.OngoingRanges)
			}
			for _, d := range out.Days {
				balance := int64(1_000_000)
				if !d.Date.Before(date(tc.today)) && !d.Date.Before(want.PlanDate()) {
					balance -= required
				}
				if d.ExpectedBalance.Amount != balance || d.MoneyForLife.Amount != 1_000_000-required {
					t.Fatalf("charge missing or repeated: %+v", d)
				}
				if d.Date == want.PlanDate() {
					if !reflect.DeepEqual(d.Events, []domain.EventOccurrence{want}) || d.RequiredTotal.Amount != 180_000 {
						t.Fatalf("start day: %+v", d)
					}
				} else if len(d.Events) != 0 || d.RequiredTotal.Amount != 0 {
					t.Fatalf("duplicate day entry: %+v", d)
				}
			}
		})
	}
}

func TestExpenseRangeHorizonAndOptional(t *testing.T) {
	in := baseInput("2026-08-01T09:00:00Z", "2026-08-01T08:00:00Z", 10_000, 100, domain.HorizonNextIncome, "")
	in.RangeTo = date("2026-08-02")
	optional := rangeExpense("2026-07-31", "2026-08-02", 1800)
	optional.Necessity = domain.NecessityOptional
	exact := event(domain.EventKindExpense, domain.NecessityRequired, 350, "2026-08-01")
	exact.AmountMin = moneyPtr(250)
	in.Events = []domain.FinancialEvent{optional, exact,
		rangeExpense("2026-07-30", "2026-08-01", 500),
		rangeExpense("2026-08-02", "2026-08-03", 700),
		event(domain.EventKindIncome, domain.NecessityRequired, 2000, "2026-08-02")}
	// A reconciliation after AsOf cannot suppress today's plans.
	in.Anchors = []domain.BalanceAnchor{in.Anchor, {AnchoredAt: at("2026-08-02T08:00:00Z"), Amount: domain.Rub(42)}}
	out := rangeCalendars(t, in)
	s := out.Summary
	if len(out.OngoingRanges) != 2 || s.DaysUntilHorizon != 1 || s.RequiredRemaining.Amount != 850 ||
		s.OptionalRemaining.Amount != 1800 || s.DayCostRemaining.Amount != 100 || s.MoneyForLife.Amount != 9050 ||
		out.Days[0].ExpectedBalance.Amount != 7250 || out.Days[1].ExpectedBalance.Amount != 8450 {
		t.Fatalf("wrong horizon or necessity: %+v %+v", s, out.Days)
	}
	if d := out.Days[0]; len(d.Events) != 1 || d.Events[0].DateTo != nil || *d.Events[0].AmountMin != domain.Rub(250) ||
		d.RequiredTotal.Amount != 350 || d.OptionalTotal.Amount != 0 {
		t.Fatalf("amount-only plan or totals changed: %+v", d)
	}
}

func TestExpenseRangeReplacementStatusAndSource(t *testing.T) {
	in := baseInput("2026-08-01T09:00:00Z", "2026-08-01T08:00:00Z", 10_000, 1500, domain.HorizonCustomDate, "2026-08-01")
	old := rangeExpense("2026-07-28", "2026-08-01", 500)
	moved := rangeExpense("2026-07-31", "2026-08-02", 1800)
	moved.AmountMin = moneyPtr(1300)
	key := domain.OperationKey{EventID: old.ID, OriginalDate: old.Recurrence.StartDate}
	goal := uuid.New()
	in.Events = []domain.FinancialEvent{old, moved}
	in.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
	in.PlanGoalIDs = map[domain.OperationKey]uuid.UUID{key: goal}
	checkOpen := func() {
		t.Helper()
		out := rangeCalendars(t, in)
		if len(out.OngoingRanges) != 1 || len(out.Days[0].Events) != 0 || out.Summary.RequiredRemaining.Amount != 0 ||
			out.Summary.MoneyForLife.Amount != 8500 || out.Days[0].ExpectedBalance.Amount != 8500 {
			t.Fatalf("wrong goal charge: %+v %+v", out, out.Summary)
		}
		o := out.OngoingRanges[0]
		if o.OperationKey() != key || o.PlanDate() != moved.Recurrence.StartDate || o.PlannedGoalID != goal ||
			*o.DateTo != *moved.DateTo || *o.AmountMin != *moved.AmountMin || o.Amount != moved.Amount {
			t.Fatalf("wrong replacement: %+v", o)
		}
	}
	checkOpen()
	in.Occurrences = []domain.EventOccurrence{{EventID: old.ID, Date: key.OriginalDate, Status: domain.OccurrenceCancelled}}
	if out := rangeCalendars(t, in); len(out.OngoingRanges) != 0 || len(out.Days[0].Events) != 0 {
		t.Fatalf("cancellation became an ongoing plan: %+v", out)
	}
	in.RangeFrom = moved.Recurrence.StartDate
	cancelled := rangeCalendars(t, in).Days[0]
	if len(cancelled.Events) != 1 || cancelled.Events[0].Status != domain.OccurrenceCancelled ||
		cancelled.Events[0].OperationKey() != key || *cancelled.Events[0].DateTo != *moved.DateTo ||
		*cancelled.Events[0].AmountMin != *moved.AmountMin || cancelled.RequiredTotal.Amount != 0 {
		t.Fatalf("cancelled plan lost bounds: %+v", cancelled)
	}

	// Pay less than the estimate from free funds instead of the goal.
	in.RangeFrom = in.RangeTo
	paid := domain.EventOccurrence{EventID: old.ID, Date: key.OriginalDate, Status: domain.OccurrenceConfirmed,
		Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, EffectiveAt: &in.AsOf,
		Amount: domain.Rub(1200), CountsTowardDayBudget: true}
	in.Occurrences[0] = paid
	out := rangeCalendars(t, in)
	if len(out.OngoingRanges) != 0 || len(out.Days[0].Events) != 1 || out.Days[0].RequiredTotal.Amount != 1200 ||
		out.Summary.CurrentBalance.Amount != 8800 || out.Summary.RequiredRemaining.Amount != 0 ||
		out.Summary.DayCostRemaining.Amount != 300 || out.Summary.MoneyForLife.Amount != 8500 {
		t.Fatalf("wrong fact: %+v %+v", out, out.Summary)
	}
	fact := out.Days[0].Events[0]
	if fact.OperationKey() != key || fact.PlanDate() != moved.Recurrence.StartDate || fact.PlannedGoalID != goal ||
		fact.FundingGoalID != uuid.Nil || fact.Amount != paid.Amount || *fact.PlannedAmount != moved.Amount ||
		*fact.AmountMin != *moved.AmountMin || *fact.DateTo != *moved.DateTo || in.Occurrences[0] != paid {
		t.Fatalf("fact or snapshot changed: %+v", fact)
	}
	in.Occurrences = nil
	checkOpen()
	in.Events = in.Events[:1]
	in.OperationExceptions[0].ReplacementID = nil
	if out := rangeCalendars(t, in); len(out.OngoingRanges) != 0 {
		t.Fatalf("deleted plan returned: %+v", out)
	}
}

func TestExpenseRangeOverflowAndRecovery(t *testing.T) {
	in := baseInput("2026-08-01T09:00:00Z", "2026-08-01T08:00:00Z", domain.MaxMoney, 0, domain.HorizonCustomDate, "2026-08-01")
	in.Events = []domain.FinancialEvent{
		rangeExpense("2026-07-31", "2026-08-02", domain.MaxMoney),
		event(domain.EventKindExpense, domain.NecessityRequired, 1, "2026-08-01"),
	}
	var overflow *domain.DomainError
	if _, err := CalculateContext(t.Context(), in); !errors.As(err, &overflow) || overflow.Code != "CALCULATION_OVERFLOW" {
		t.Fatalf("carried charge overflow: %v", err)
	}
	only, err := OperationDays(t.Context(), in)
	if err != nil || len(only.OngoingRanges) != 1 || len(only.Days[0].Events) != 1 {
		t.Fatalf("unavailable recovery view: %+v %v", only, err)
	}
	snapshot := domain.FinancialSnapshot{Settings: in.Settings, Events: in.Events}
	q := CalendarCushionRequest{TargetDays: 1, ReserveKopecks: domain.MaxMoney}
	c, err := CalculateCalendarCushion(t.Context(), snapshot, in.AsOf, q)
	if err != nil || c.Base.TargetKopecks != "9007199254740992" || *c.Base.DeficitKopecks != "1" {
		t.Fatalf("cushion should retain arbitrary precision: %+v %v", c, err)
	}
	in.Events[0].Amount.Amount--
	if out := rangeCalendars(t, in); out.Summary.MoneyForLife.Amount != 0 || out.Days[0].RequiredTotal.Amount != 1 {
		t.Fatalf("exact limit: %+v", out)
	}
}

func TestExpenseRangeCushionAndChallenge(t *testing.T) {
	now := at("2026-07-29T21:00:00Z") // 30 July in Moscow.
	goal := uuid.New()
	warcraft := rangeExpense("2026-07-28", "2026-07-31", 180_000)
	warcraft.Comment, warcraft.AmountMin = "Warcraft", moneyPtr(130_000)
	optional := rangeExpense("2026-07-28", "2026-08-01", 900_000)
	optional.Necessity = domain.NecessityOptional
	selected := rangeExpense("2026-07-28", "2026-07-30", 30_000)
	other := rangeExpense("2026-07-29", "2026-08-02", 900_000)
	expired := rangeExpense("2026-07-27", "2026-07-29", 900_000)
	snapshot := domain.FinancialSnapshot{
		Settings:  domain.UserSettings{BaseDayCost: domain.Rub(0)},
		Events:    []domain.FinancialEvent{warcraft, optional, selected, other, expired},
		Transfers: []domain.SavingsTransfer{{ToGoalID: goal, Amount: 200_000, EffectiveAt: now}},
		PlanGoalIDs: map[domain.OperationKey]uuid.UUID{
			{EventID: selected.ID, OriginalDate: selected.Recurrence.StartDate}: goal,
			{EventID: other.ID, OriginalDate: other.Recurrence.StartDate}:       uuid.New(),
		},
	}
	q := CalendarCushionRequest{ReserveKopecks: 150_000, TargetDays: 2, Scenario: &CushionScenario{
		ReserveKopecks: new(int64(190_000)), Purchase: &CushionPurchase{Date: date("2026-07-31"), AmountKopecks: 10_001},
	}}
	c, err := CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil {
		t.Fatal(err)
	}
	b, s := c.Base, c.Scenario
	if b.FullDays != 0 || *b.ShortfallDate != "2026-07-30" || *b.DeficitKopecks != "30000" || b.TargetKopecks != "180000" ||
		!reflect.DeepEqual(b.Payments, []CushionPayment{{"Warcraft", 180_000}}) || *b.RemainingKopecks != "30000" {
		t.Fatalf("base: %+v", b)
	}
	if s.FullDays != 1 || *s.ShortfallDate != "2026-07-31" || *s.DeficitKopecks != "1" || s.TargetKopecks != "190001" ||
		s.RequiredKopecks != "180000" || len(s.Payments) != 0 {
		t.Fatalf("scenario: %+v", s)
	}
	if days, err := GoalRunway(t.Context(), snapshot, now, goal); err != nil || days != 0 {
		t.Fatalf("goal must cover both free and selected expenses: %d %v", days, err)
	}

	// A cancellation removes the free charge. The other goal, optional
	// purchase and expired expense cannot shorten the challenge.
	snapshot.Occurrences = []domain.EventOccurrence{{EventID: warcraft.ID, Date: warcraft.Recurrence.StartDate, Status: domain.OccurrenceCancelled}}
	if days, err := GoalRunway(t.Context(), snapshot, now, goal); err != nil || days != 366 {
		t.Fatalf("goal after cancellation: %d %v", days, err)
	}
	// A posted purchase consumes only its actual amount from the day cost.
	snapshot.Settings.BaseDayCost = domain.Rub(200_000)
	fact := domain.PlannedOccurrence(warcraft, warcraft.Recurrence.StartDate)
	fact.Status, fact.Amount, fact.EffectiveAt, fact.CountsTowardDayBudget = domain.OccurrenceConfirmed, domain.Rub(195_000), &now, true
	snapshot.Occurrences[0] = fact
	c, err = CalculateCalendarCushion(t.Context(), snapshot, now, q)
	if err != nil || c.Base.FullDays != 1 || c.Base.TargetKopecks != "205000" || c.Base.RequiredKopecks != "0" {
		t.Fatalf("plan counted alongside posted expense: %+v %v", c, err)
	}
}

func TestExpenseRangeDoesNotExpandHiddenDates(t *testing.T) {
	in := baseInput("2026-08-01T09:00:00Z", "2026-08-01T08:00:00Z", 10_000, 0, domain.HorizonCustomDate, "2026-08-01")
	// Expanding the window back to the range start would also generate
	// over 700,000 unrelated daily occurrences, exceeding the cap.
	daily := event(domain.EventKindExpense, domain.NecessityRequired, 1, "0001-01-01")
	daily.Recurrence.Type, daily.Recurrence.IntervalDays = domain.RecurrenceEveryNDays, new(1)
	in.Events = []domain.FinancialEvent{daily, rangeExpense("0001-01-01", "9999-12-31", 1800)}
	out := rangeCalendars(t, in)
	if len(out.OngoingRanges) != 1 || len(out.Days[0].Events) != 1 || out.Summary.RequiredRemaining.Amount != 1801 {
		t.Fatalf("unexpected projection: %+v %+v", out, out.Summary)
	}
	in.RangeFrom, in.RangeTo = date("9999-12-31"), date("9999-12-31")
	only, err := OperationDays(t.Context(), in)
	if err != nil || len(only.OngoingRanges) != 1 || len(only.Days[0].Events) != 1 {
		t.Fatalf("last calendar day: %+v %v", only, err)
	}
}
