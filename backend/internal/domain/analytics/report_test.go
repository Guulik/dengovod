package analytics_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/analytics"
	"github.com/google/uuid"
)

func paid(at time.Time, amount int64) domain.EventOccurrence {
	return domain.EventOccurrence{
		EventID: uuid.New(), Date: domain.DateFromTime(at), Status: domain.OccurrenceConfirmed,
		Kind: domain.EventKindExpense, EffectiveAt: &at, Amount: domain.Rub(amount),
	}
}

func report(t *testing.T, s domain.FinancialSnapshot, at time.Time, month string) analytics.Report {
	t.Helper()
	r, err := analytics.Calculate(t.Context(), s, at, month)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMonthlyFactsCapitalAndCategories(t *testing.T) {
	start := time.Date(2026, 1, 31, 21, 0, 0, 0, time.UTC)
	now := start.AddDate(0, 0, 1)
	jan := start.Add(-time.Hour)
	goal, other, category := uuid.New(), uuid.New(), uuid.New()
	food, book, income := paid(start, 501), paid(now, 1000), paid(now, 10_000)
	food.CountsTowardDayBudget, food.CategoryID, food.Sequence = true, &category, 4
	book.FundingGoalID, book.Comment, book.Sequence = goal, "Книга", 5
	income.Kind, income.Sequence = domain.EventKindIncome, 6
	legacy := paid(start.Add(-1), 100)
	legacy.LegacyFact = true
	s := domain.FinancialSnapshot{
		Categories: []domain.Category{{ID: category, Name: "Еда"}},
		Settings:   domain.UserSettings{BaseDayCost: domain.Rub(1000)},
		Anchors: []domain.BalanceAnchor{
			{AnchoredAt: jan, Amount: domain.Rub(10_000), Sequence: 1},
			{AnchoredAt: start, Amount: domain.Rub(20_000), Sequence: 2},
		},
		Occurrences: []domain.EventOccurrence{income, food, book, paid(now.Add(1), 22)},
		LegacyFacts: []domain.EventOccurrence{legacy},
		Transfers: []domain.SavingsTransfer{
			{ToGoalID: goal, EffectiveAt: start, Amount: 4000, Sequence: 3},
			{FromGoalID: goal, ToGoalID: other, EffectiveAt: now, Amount: 1500, Sequence: 7},
			{FromGoalID: other, EffectiveAt: now, Amount: 100, Sequence: 8},
		},
	}
	r := report(t, s, now, "")
	if r.Month != "2026-02" || r.Today != "2026-02-02" || r.Days != 2 || r.Income != 10_000 ||
		r.Expenses != 1501 || *r.Daily != 751 || *r.SavingsRate != "85.0" || r.Surplus != 8499 {
		t.Fatalf("wrong month totals %+v", r)
	}
	if len(r.Largest) != 2 || r.Largest[0].Comment != "Книга" || len(r.Categories) != 2 ||
		r.Categories[0].Name != "Без категории" || r.Categories[1].Name != "Еда" || r.Categories[1].Percent != "33.4" {
		t.Fatalf("wrong breakdown %+v", r)
	}
	if len(r.Trend) != 6 || r.Trend[3].Capital != nil || *r.Trend[4].Capital != 8900 || r.Trend[4].Expenses != 100 ||
		r.Trend[4].InGoals != 0 || *r.Trend[5].Capital != 28000 || r.Trend[5].InGoals != 2900 {
		t.Fatalf("wrong month end balances %+v", r.Trend)
	}
	january := report(t, s, now, "2026-01")
	if january.Days != 31 || january.Through != "2026-01-31" || january.Expenses != 100 ||
		january.SavingsRate != nil || january.Plan.WithoutPlan != 1 || january.Plan.Accuracy != nil {
		t.Fatalf("wrong legacy month %+v", january)
	}
}

func TestPlanDatesRangesCancellationsAndDetachedFacts(t *testing.T) {
	start := time.Date(2024, 1, 31, 0, 0, 0, 0, domain.Moscow)
	next := start.AddDate(0, 0, 2)
	last := next.AddDate(0, 0, 27)
	now := last.Add(time.Hour)
	jan31, feb2 := domain.DateFromTime(start), domain.DateFromTime(next)
	rangeFact := paid(next, 150)
	rangeFact.Date = jan31
	event := domain.FinancialEvent{ID: rangeFact.EventID, Kind: domain.EventKindExpense, Amount: domain.Rub(200),
		AmountMin: new(domain.Rub(100)), DateTo: &feb2, Recurrence: domain.RecurrenceRule{StartDate: jan31, Type: domain.RecurrenceNone}}
	series := domain.FinancialEvent{ID: uuid.New(), Kind: domain.EventKindExpense, Amount: domain.Rub(50),
		Recurrence: domain.RecurrenceRule{StartDate: feb2, Type: domain.RecurrenceEveryNDays, IntervalDays: new(7)}}
	cancel := domain.PlannedOccurrence(series, feb2.AddDays(7))
	cancel.Status = domain.OccurrenceCancelled
	move := domain.FinancialEvent{ID: uuid.New(), Kind: domain.EventKindExpense, Amount: domain.Rub(99),
		Recurrence: domain.RecurrenceRule{StartDate: feb2.AddDays(23), Type: domain.RecurrenceNone}}
	moved := paid(last, 99)
	moved.EventID, moved.Date = series.ID, feb2.AddDays(14)
	removed := paid(next, 1)
	removed.SeriesDeleted = true
	s := domain.FinancialSnapshot{
		Events:              []domain.FinancialEvent{event, series, move},
		OperationExceptions: []domain.OperationException{{Key: moved.OperationKey(), ReplacementID: &move.ID}},
		Occurrences:         []domain.EventOccurrence{cancel, rangeFact, moved, removed},
	}
	if r := report(t, s, now, "2024-01"); r.Plan.Expenses != 200 || r.Expenses != 0 {
		t.Fatalf("plan incorrectly moved with payment %+v", r)
	}
	r := report(t, s, now, "")
	if r.Days != 29 || r.Expenses != 250 || r.Plan.Expenses != 199 || r.Plan.Compared != 2 ||
		r.Plan.Matched != 1 || *r.Plan.Accuracy != "50.0" || r.Plan.WithoutPlan != 1 {
		t.Fatalf("wrong plan or matches %+v", r)
	}
	for price, want := range map[int64]int{99: 0, 100: 1, 200: 1, 201: 0} {
		s.Occurrences[1].Amount = domain.Rub(price)
		if got := report(t, s, now, "").Plan.Matched; got != want {
			t.Fatalf("price %d matched %d", price, got)
		}
	}
}

func TestLimitsEmptyAndCancellation(t *testing.T) {
	s := domain.FinancialSnapshot{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Moscow)
	minimum := report(t, s, now, "0001-01")
	if len(minimum.Trend) != 1 || minimum.Daily != nil || minimum.SavingsRate != nil ||
		minimum.Plan.Accuracy != nil || minimum.Categories == nil || minimum.Largest == nil {
		t.Fatalf("empty history %+v", minimum)
	}
	for _, month := range []string{"0000-01", "2026-1", "2026-02", "2026-13", "2026-01-01"} {
		if _, err := analytics.Calculate(t.Context(), s, now, month); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid month %q accepted", month)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := analytics.Calculate(ctx, s, now, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation %v", err)
	}
	income := paid(now, 1)
	income.Kind = domain.EventKindIncome
	s.Occurrences = []domain.EventOccurrence{income, paid(now, domain.MaxMoney)}
	r := report(t, s, now, "")
	if *r.SavingsRate != "-900719925474099000.0" || *r.Daily != domain.MaxMoney || r.Categories[0].Percent != "100.0" {
		t.Fatalf("unsafe amount or ratio %+v", r)
	}
	s.Occurrences = append(s.Occurrences, paid(now, 1))
	if got, err := analytics.Calculate(t.Context(), s, now, ""); !errors.Is(err, domain.ErrConflict) || !reflect.DeepEqual(got, analytics.Report{}) {
		t.Fatalf("partial or wrapped totals %+v %v", got, err)
	}
}

func TestFiveLargestSortedIncludingTies(t *testing.T) {
	now := time.Date(2026, 3, 15, 0, 0, 0, 0, domain.Moscow)
	var s domain.FinancialSnapshot
	for i, amount := range []int64{4, 1, 3, 10, 2, 4, 5} {
		s.Occurrences = append(s.Occurrences, paid(now.AddDate(0, 0, -i), amount))
	}
	r := report(t, s, now, "")
	if len(r.Largest) != 5 || r.Expenses != 29 || len(r.Categories) != 1 || r.Categories[0].Amount != 29 ||
		r.Largest[2].Date != "2026-03-15" || r.Largest[3].Date != "2026-03-10" {
		t.Fatalf("incorrect ranking %+v", r)
	}
	for i, amount := range []int64{10, 5, 4, 4, 3} {
		if r.Largest[i].Amount != amount {
			t.Fatalf("item %d got %d", i, r.Largest[i].Amount)
		}
	}
}
