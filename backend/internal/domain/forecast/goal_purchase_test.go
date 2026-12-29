package forecast

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func goalPayment(goal uuid.UUID, amount int64, when time.Time, seq int64) domain.EventOccurrence {
	return domain.EventOccurrence{
		EventID: uuid.New(), Date: domain.DateFromTime(when), Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired,
		Status: domain.OccurrenceConfirmed, EffectiveAt: &when, Sequence: seq, FundingGoalID: goal, Amount: domain.Rub(amount),
	}
}

func TestGoalPaymentCalendarAndDayBudget(t *testing.T) {
	const rub = 100
	input := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", 6000*rub, 1500*rub, domain.HorizonCustomDate, "2026-07-11")
	goal, category := uuid.New(), uuid.New()
	input.Transfers = []domain.SavingsTransfer{{ToGoalID: goal, Amount: 2000 * rub, EffectiveAt: input.Anchor.AnchoredAt, Sequence: 1}}
	original := event(domain.EventKindExpense, domain.NecessityRequired, 800*rub, "2026-07-10")
	moved := event(domain.EventKindExpense, domain.NecessityRequired, 1000*rub, "2026-07-11")
	key := domain.OperationKey{EventID: original.ID, OriginalDate: original.Recurrence.StartDate}
	input.Events = []domain.FinancialEvent{original, moved}
	input.OperationExceptions = []domain.OperationException{{Key: key, ReplacementID: &moved.ID}}
	fact := goalPayment(goal, 1000*rub, input.AsOf, 2)
	fact.EventID, fact.Date, fact.CategoryID = key.EventID, key.OriginalDate, &category
	input.Occurrences = []domain.EventOccurrence{fact}
	out, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	day := out.Days[0]
	if out.Summary == nil || out.Summary.CurrentBalance.Amount != 4000*rub || out.Summary.DayCostRemaining.Amount != 1500*rub || out.Summary.MoneyForLife.Amount != 2500*rub || out.Summary.RequiredRemaining.Amount != 0 || day.ExpectedBalance.Amount != 2500*rub {
		t.Fatalf("changed free budget: %+v %+v", out.Summary, day)
	}
	if len(day.Events) != 1 || day.RequiredTotal != fact.Amount || day.OptionalTotal.Amount != 0 || day.IncomeTotal.Amount != 0 {
		t.Fatalf("expected one expense: %+v", day)
	}
	got := day.Events[0]
	if got.OperationKey() != key || got.PlanDate() != input.RangeFrom || got.PlanMissing || got.FundingGoalID != goal || got.CategoryID == nil || *got.CategoryID != category {
		t.Fatalf("lost payment identity: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || bytes.Contains(raw, []byte(goal.String())) || bytes.Contains(raw, []byte("FundingGoalID")) {
		t.Fatalf("exposed internal funding: %s %v", raw, err)
	}
	balances, err := SavingsBalances(t.Context(), input)
	if err != nil || balances[goal] != 1000*rub {
		t.Fatalf("goal balances: %v, %v", balances, err)
	}
	input.AsOf = input.RangeFrom.AddDays(1).Time()
	amount, _, err := EstimatedBalance(t.Context(), input)
	if err != nil || amount.Amount != 2500*rub {
		t.Fatalf("completed day: %v, %v", amount, err)
	}
	// Without a funding ID this same fact follows the original free path.
	input.Occurrences[0].FundingGoalID = uuid.Nil
	amount, _, err = EstimatedBalance(t.Context(), input)
	if err != nil || amount.Amount != 1500*rub {
		t.Fatalf("free expense: %v, %v", amount, err)
	}
}

func TestGoalPaymentInvalidPosting(t *testing.T) {
	in := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", 500, 100, domain.HorizonCustomDate, "2026-07-11")
	for _, tc := range []struct {
		name   string
		change func(*domain.EventOccurrence)
	}{
		{"income", func(o *domain.EventOccurrence) { o.Kind = domain.EventKindIncome }},
		{"marked", func(o *domain.EventOccurrence) { o.CountsTowardDayBudget = true }},
		{"zero", func(o *domain.EventOccurrence) { o.Amount = domain.Rub(0) }},
		{"negative", func(o *domain.EventOccurrence) { o.Amount = domain.Rub(-1) }},
		{"currency", func(o *domain.EventOccurrence) { o.Amount.Currency = "USD" }},
		{"no date", func(o *domain.EventOccurrence) { o.EffectiveAt = nil }},
		{"unconfirmed", func(o *domain.EventOccurrence) { o.Status = domain.OccurrenceCancelled }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := goalPayment(uuid.New(), 1, in.AsOf, 1)
			tc.change(&o)
			in.Occurrences = []domain.EventOccurrence{o}
			if got, err := SavingsBalances(t.Context(), in); got != nil || !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("savings accepted invalid purchase: %v %v", got, err)
			}
			if out, err := CalculateContext(t.Context(), in); out.Summary != nil || !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("forecast accepted invalid purchase: %v", err)
			}
			out, err := OperationDays(t.Context(), in)
			if err == nil && len(out.Days) == 1 {
				changed, checkErr := ValidateDayTotalsChange(domain.DayProjection{DayCost: in.Settings.BaseDayCost}, out.Days[0])
				t.Fatalf("operation view accepted invalid purchase: reserve changed=%v, totals error=%v", changed, checkErr)
			}
			if !errors.Is(err, domain.ErrValidation) || len(out.Days) != 0 {
				t.Fatalf("expected validation without a partial day: %+v, %v", out, err)
			}
		})
	}
	in.Occurrences = []domain.EventOccurrence{goalPayment(uuid.New(), domain.MaxMoney+1, in.AsOf, 1)}
	wantHistoryOverflow(t, in)
	if out, err := OperationDays(t.Context(), in); !errors.Is(err, domain.ErrConflict) || len(out.Days) != 0 {
		t.Fatalf("expected individual amount overflow: %+v, %v", out, err)
	}
}

func TestGoalPaymentChecksIntermediateAmounts(t *testing.T) {
	const m = domain.MaxMoney
	now := at("2026-07-11T12:00:00Z")
	a, b := uuid.New(), uuid.New()
	// Before any reconciliation, total savings still fit, but a single
	// goal crosses the lower bound between two simultaneous moves.
	in := Input{AsOf: now, Transfers: []domain.SavingsTransfer{
		{FromGoalID: b, ToGoalID: a, Amount: 1, EffectiveAt: now, Sequence: 3},
		{FromGoalID: a, ToGoalID: b, Amount: m, EffectiveAt: now, Sequence: 1},
	}, Occurrences: []domain.EventOccurrence{goalPayment(a, 1, now, 2)}}
	wantHistoryOverflow(t, in)
	in.Occurrences[0].Sequence = 4
	if got, err := SavingsBalances(t.Context(), in); err != nil || got[a] != -m || got[b] != m-1 {
		t.Fatalf("wrong posting order: %v %v", got, err)
	}
	// Both individual balances fit. Their sum crosses the limit before
	// a later allocation and the first anchor.
	in = Input{AsOf: now, Occurrences: []domain.EventOccurrence{goalPayment(b, 1, now, 2), goalPayment(a, m, now, 1)},
		Transfers: []domain.SavingsTransfer{{ToGoalID: b, Amount: 1, EffectiveAt: now, Sequence: 3}},
		Anchors:   []domain.BalanceAnchor{{Amount: domain.Rub(0), AnchoredAt: now, Sequence: 4}}}
	wantHistoryOverflow(t, in)
	// A later anchor cannot mask a raw or reserve-adjusted capital underflow.
	for _, reserve := range []int64{0, 1} {
		yesterday := now.AddDate(0, 0, -1)
		in = Input{AsOf: now, Settings: domain.UserSettings{BaseDayCost: domain.Rub(reserve)},
			Anchors:     []domain.BalanceAnchor{{Amount: domain.Rub(0), AnchoredAt: yesterday}, {Amount: domain.Rub(1), AnchoredAt: now, Sequence: 4}},
			Occurrences: []domain.EventOccurrence{goalPayment(a, 1, now, 3), goalPayment(uuid.Nil, m-reserve, now, 2)}}
		wantHistoryOverflow(t, in)
		in.Occurrences[0].Sequence = 5
		if got, err := SavingsBalances(t.Context(), in); err != nil || got[a] != -1 {
			t.Fatalf("payment after reconciliation: %v %v", got, err)
		}
	}
}

func TestGoalPaymentRemovalRechecksCapital(t *testing.T) {
	now := at("2026-07-11T09:00:00Z")
	goal := uuid.New()
	in := Input{AsOf: now, Transfers: []domain.SavingsTransfer{{ToGoalID: goal, Amount: 1, EffectiveAt: now, Sequence: 1}},
		Occurrences: []domain.EventOccurrence{goalPayment(goal, 1, now, 2)},
		Anchors:     []domain.BalanceAnchor{{Amount: domain.Rub(domain.MaxMoney), AnchoredAt: now, Sequence: 3}}}
	balances, err := SavingsBalances(t.Context(), in)
	if err != nil || balances[goal] != 0 {
		t.Fatalf("paid goal: %v %v", balances, err)
	}
	in.Occurrences = nil
	wantHistoryOverflow(t, in)
}

func TestGoalPaymentAlongsideFreeAndLegacyFacts(t *testing.T) {
	in := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", 4000, 1500, domain.HorizonCustomDate, "2026-07-11")
	paid := goalPayment(uuid.New(), 1000, in.AsOf, 3)
	paid.Necessity = domain.NecessityOptional
	paid.SeriesDeleted = true
	free := goalPayment(uuid.Nil, 200, in.AsOf, 2)
	free.CountsTowardDayBudget = true
	legacy := goalPayment(uuid.Nil, 100, in.AsOf, 1)
	legacy.LegacyFact = true
	in.Occurrences = []domain.EventOccurrence{paid, free}
	in.LegacyFacts = []domain.EventOccurrence{legacy}
	out, err := CalculateContext(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	day := out.Days[0]
	if len(day.Events) != 3 || day.OptionalTotal.Amount != 1000 || day.RequiredTotal.Amount != 300 || day.ExpectedBalance.Amount != 2400 || out.Summary.CurrentBalance.Amount != 3700 || out.Summary.DayCostRemaining.Amount != 1300 {
		t.Fatalf("mixed funding: %+v %+v", day, out.Summary)
	}
	only, err := OperationDays(t.Context(), in)
	if err != nil || len(only.Days[0].Events) != 3 || !only.Days[0].Events[0].PlanMissing || only.Days[0].Events[0].FundingGoalID != paid.FundingGoalID {
		t.Fatalf("detached payment: %+v %v", only, err)
	}
	in.Occurrences = in.Occurrences[1:]
	without, err := CalculateContext(t.Context(), in)
	if err != nil || *without.Summary != *out.Summary || len(without.Days[0].Events) != 2 || without.Days[0].OptionalTotal.Amount != 0 {
		t.Fatalf("removal changed free projection: %+v %v", without, err)
	}
}

func TestGoalPaymentOperationWindow(t *testing.T) {
	in := baseInput("2026-07-11T12:00:00Z", "2026-07-11T08:00:00Z", 500, 100, domain.HorizonCustomDate, "2026-07-11")
	paid := goalPayment(uuid.New(), domain.MaxMoney, in.AsOf, 1)
	paid.Date = in.RangeFrom.AddDays(-1)
	old := goalPayment(uuid.New(), 10, in.AsOf.AddDate(0, 0, -1), 2)
	old.Date = in.RangeFrom
	old.CountsTowardDayBudget = true
	future := goalPayment(uuid.New(), 10, in.AsOf.Add(time.Nanosecond), 3)
	future.CountsTowardDayBudget = true
	in.Occurrences = []domain.EventOccurrence{old, future, paid}
	out, err := OperationDays(t.Context(), in)
	if err != nil || len(out.Days) != 1 || len(out.Days[0].Events) != 1 || out.Days[0].Events[0].EventID != paid.EventID {
		t.Fatalf("unexpected window: %+v, %v", out, err)
	}
	if changed, err := ValidateDayTotalsChange(domain.DayProjection{DayCost: in.Settings.BaseDayCost}, out.Days[0]); err != nil || changed {
		t.Fatalf("goal payment changed reserve: %v, %v", changed, err)
	}
	// Each visible amount fits even though their sum cannot be shown.
	in.Occurrences = append(in.Occurrences, goalPayment(uuid.Nil, 1, in.AsOf, 4))
	out, err = OperationDays(t.Context(), in)
	if err != nil || len(out.Days[0].Events) != 2 {
		t.Fatalf("lost access on aggregate overflow: %+v %v", out, err)
	}
	if _, err = ValidateDayTotalsChange(domain.DayProjection{}, out.Days[0]); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected aggregate overflow: %v", err)
	}
	in.RangeFrom, in.RangeTo = paid.Date, paid.Date
	if out, err = OperationDays(t.Context(), in); !errors.Is(err, domain.ErrValidation) || len(out.Days) != 0 {
		t.Fatalf("visible invalid payment accepted: %+v %v", out, err)
	}
}
