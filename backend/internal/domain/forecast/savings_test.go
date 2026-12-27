package forecast

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func TestSavingsMaximumAllocationOnFirstVisibleDay(t *testing.T) {
	input := baseInput("2026-07-02T12:00:00Z", "2026-07-01T08:00:00Z", domain.MaxMoney, 0, domain.HorizonCustomDate, "2026-07-02")
	input.Transfers = []domain.SavingsTransfer{{ToGoalID: uuid.UUID{1}, Amount: domain.MaxMoney, EffectiveAt: input.AsOf, Sequence: 1}}
	input.Events = []domain.FinancialEvent{event(domain.EventKindExpense, domain.NecessityRequired, 1, "2026-07-02")}
	t.Run("required plan", func(t *testing.T) {
		out, err := CalculateContext(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		if out.Summary.CurrentBalance.Amount != 0 || out.Summary.MoneyForLife.Amount != -1 ||
			out.Days[0].ExpectedBalance.Amount != -1 || out.Days[0].MoneyForLife.Amount != -1 {
			t.Fatalf("unexpected projection: %+v, %+v", out.Summary, out.Days[0])
		}
	})
	t.Run("posted expense", func(t *testing.T) {
		posted := input
		posted.Occurrences = []domain.EventOccurrence{{
			EventID: uuid.New(), Date: input.RangeFrom, EffectiveAt: &input.AsOf, Sequence: 2,
			Status: domain.OccurrenceConfirmed, Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, Amount: domain.Rub(1),
		}}
		out, err := CalculateContext(t.Context(), posted)
		if err != nil {
			t.Fatal(err)
		}
		if out.Summary.CurrentBalance.Amount != -1 || out.Summary.MoneyForLife.Amount != -2 ||
			out.Days[0].ExpectedBalance.Amount != -2 || out.Days[0].RequiredTotal.Amount != 2 {
			t.Fatalf("unexpected projection: %+v, %+v", out.Summary, out.Days[0])
		}
	})
	t.Run("forecast below minimum", func(t *testing.T) {
		tooMuch := input
		tooMuch.DayCosts = []domain.DayCostVersion{{EffectiveFrom: input.RangeFrom, Amount: domain.Rub(domain.MaxMoney)}}
		var de *domain.DomainError
		if _, err := CalculateContext(t.Context(), tooMuch); !errors.As(err, &de) || de.Code != "CALCULATION_OVERFLOW" {
			t.Fatalf("expected real forecast overflow, got %v", err)
		}
	})
}

func TestSavingsLaterAnchorDiscardsUnusedChange(t *testing.T) {
	input := baseInput("2026-07-03T12:00:00Z", "2026-07-01T08:00:00Z", domain.MaxMoney, 0, domain.HorizonCustomDate, "2026-07-03")
	input.RangeFrom = date("2026-07-01")
	input.Anchors = []domain.BalanceAnchor{input.Anchor, {AnchoredAt: input.AsOf, Amount: domain.Rub(0), Sequence: 2}}
	input.Transfers = []domain.SavingsTransfer{{ToGoalID: uuid.UUID{1}, Amount: domain.MaxMoney, EffectiveAt: at("2026-07-02T08:00:00Z"), Sequence: 1}}
	input.Overrides = []domain.DayCostOverride{{DateFrom: date("2026-07-02"), DateTo: date("2026-07-02"), DailyAmount: domain.Rub(1)}}
	out, err := CalculateContext(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{domain.MaxMoney, -1, 0} {
		day := out.Days[i]
		if day.ExpectedBalance.Amount != want || day.MoneyForLife.Amount != 0 {
			t.Errorf("day %d: balance = %v, money for life = %v", i, day.ExpectedBalance, day.MoneyForLife)
		}
	}
}

func TestSavingsPostedExpenseBeforeLaterAnchor(t *testing.T) {
	input := baseInput("2026-07-03T12:00:00Z", "2026-07-01T08:00:00Z", domain.MaxMoney, 0, domain.HorizonCustomDate, "2026-07-03")
	input.RangeFrom = date("2026-07-01")
	posted := at("2026-07-02T08:00:00Z")
	input.Transfers = []domain.SavingsTransfer{{ToGoalID: uuid.UUID{1}, Amount: domain.MaxMoney, EffectiveAt: posted, Sequence: 1}}
	input.Occurrences = []domain.EventOccurrence{{
		EventID: uuid.New(), Date: date("2026-07-02"), EffectiveAt: &posted, Sequence: 2,
		Status: domain.OccurrenceConfirmed, Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, Amount: domain.Rub(1),
	}}
	input.Anchors = []domain.BalanceAnchor{input.Anchor, {AnchoredAt: input.AsOf, Amount: domain.Rub(0), Sequence: 3}}
	check := func(t *testing.T, in Input, want ...int64) {
		t.Helper()
		out, err := CalculateContext(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		for i, balance := range want {
			day := out.Days[i]
			if day.ExpectedBalance.Amount != balance || day.MoneyForLife.Amount != 0 {
				t.Errorf("day %d: balance = %v, money for life = %v", i, day.ExpectedBalance, day.MoneyForLife)
			}
		}
		if out.Days[1].RequiredTotal.Amount != 1 {
			t.Fatalf("expense missing: %+v", out.Days[1])
		}
	}
	t.Run("next day", func(t *testing.T) {
		check(t, input, domain.MaxMoney, -1, 0)
	})
	t.Run("same instant later sequence", func(t *testing.T) {
		in := input
		in.Anchors = []domain.BalanceAnchor{input.Anchor, {AnchoredAt: posted, Amount: domain.Rub(0), Sequence: 3}}
		check(t, in, domain.MaxMoney, 0, 0)
	})
	t.Run("hidden reset with another anchor outside horizon", func(t *testing.T) {
		in := input
		in.RangeTo = date("2026-07-02")
		in.AsOf = at("2026-07-04T12:00:00Z")
		in.Anchors = append(in.Anchors, domain.BalanceAnchor{AnchoredAt: in.AsOf, Amount: domain.Rub(-2), Sequence: 4})
		check(t, in, domain.MaxMoney, -1)
	})
	t.Run("anchor outside horizon does not discard expense", func(t *testing.T) {
		in := input
		in.Transfers = nil
		in.Settings.HorizonCustomDate = new(date("2026-07-02"))
		out, err := CalculateContext(t.Context(), in)
		if err != nil || out.Days[0].MoneyForLife.Amount != domain.MaxMoney-1 {
			t.Fatalf("expense missing from earlier day's forecast: %+v, %v", out.Days, err)
		}
	})
	t.Run("actual balance still checked before reset", func(t *testing.T) {
		in := input
		in.Anchors = []domain.BalanceAnchor{{AnchoredAt: input.Anchor.AnchoredAt, Amount: domain.Rub(0)}, input.Anchors[1]}
		var de *domain.DomainError
		if _, err := CalculateContext(t.Context(), in); !errors.As(err, &de) || de.Code != "CALCULATION_OVERFLOW" {
			t.Fatalf("expected actual overflow before reset, got %v", err)
		}
	})
}

func TestSavingsProjectionAndHiddenHistory(t *testing.T) {
	ctx := t.Context()
	input := baseInput("2026-07-05T09:00:00Z", "2026-07-01T08:00:00Z", 100000, 100, domain.HorizonCustomDate, "2026-07-05")
	input.RangeFrom = date("2026-07-01")
	a, b := uuid.UUID{1}, uuid.UUID{2}
	input.Transfers = []domain.SavingsTransfer{
		{FromGoalID: b, ToGoalID: a, Amount: 3000, EffectiveAt: at("2026-07-03T03:00:00Z"), Sequence: 4},
		{ToGoalID: a, Amount: 30000, EffectiveAt: at("2026-07-01T08:01:00Z"), Sequence: 1},
		{ToGoalID: b, Amount: 20000, EffectiveAt: at("2026-07-01T08:01:00Z"), Sequence: 2},
		{FromGoalID: a, Amount: 5000, EffectiveAt: at("2026-07-01T21:00:00Z"), Sequence: 3},
	}
	marked := at("2026-07-04T09:00:00Z")
	input.Occurrences = []domain.EventOccurrence{{
		EventID: uuid.New(), Status: domain.OccurrenceConfirmed, Date: date("2026-07-04"), EffectiveAt: &marked,
		Amount: domain.Rub(50), Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, CountsTowardDayBudget: true,
	}}
	input.Events = []domain.FinancialEvent{
		event(domain.EventKindExpense, domain.NecessityRequired, 10000, "2026-07-05"),
		event(domain.EventKindExpense, domain.NecessityOptional, 1000, "2026-07-05"),
	}
	goals, err := SavingsBalances(ctx, input)
	if err != nil || len(goals) != 2 || goals[a] != 28000 || goals[b] != 17000 {
		t.Fatalf("goals = %v, %v", goals, err)
	}
	if got, _, err := ActualBalance(ctx, input); err != nil || got.Amount != 54950 {
		t.Fatalf("actual = %v, %v", got, err)
	}
	if got, _, err := EstimatedBalance(ctx, input); err != nil || got.Amount != 54600 {
		t.Fatalf("estimated = %v, %v", got, err)
	}
	out, err := CalculateContext(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Summary; s.CurrentBalance.Amount != 54600 || s.MoneyForLife.Amount != 44500 ||
		s.RequiredRemaining.Amount != 10000 || s.OptionalRemaining.Amount != 1000 || s.DayCostRemaining.Amount != 100 {
		t.Fatalf("summary = %+v", s)
	}
	for i, want := range []int64{49900, 54800, 54700, 54600, 43500} {
		day := out.Days[i]
		if day.ExpectedBalance.Amount != want || day.MoneyForLife.Amount != []int64{44500, 44500, 44500, 44500, 43500}[i] {
			t.Errorf("day %d: balance = %v, money for life = %v", i, day.ExpectedBalance, day.MoneyForLife)
		}
		if i < 3 && (len(day.Events) != 0 || day.IncomeTotal.Amount != 0 || day.OptionalTotal.Amount != 0 || day.RequiredTotal.Amount != 0) {
			t.Errorf("transfer counted as an event: %+v", day)
		}
	}
	input.RangeTo = input.RangeFrom
	short, err := CalculateContext(ctx, input)
	if err != nil || *short.Summary != *out.Summary || short.Days[0].MoneyForLife.Amount != 44500 {
		t.Fatalf("transfer in hidden history lost: %+v, %v", short, err)
	}
}

func TestSavingsReconciliationAtSameInstant(t *testing.T) {
	input := baseInput("2026-07-01T08:00:00.000000005Z", "2026-07-01T08:00:00.000000004Z", 70, 0, domain.HorizonCustomDate, "2026-07-01")
	input.Anchor.Sequence = 3
	a := uuid.UUID{1}
	atAnchor := input.Anchor.AnchoredAt
	input.Transfers = []domain.SavingsTransfer{
		{ToGoalID: a, Amount: 30, EffectiveAt: atAnchor, Sequence: 2},
		{FromGoalID: a, Amount: 5, EffectiveAt: atAnchor.In(domain.Moscow), Sequence: 4},
		{ToGoalID: a, Amount: 7, EffectiveAt: atAnchor.Add(-time.Nanosecond), Sequence: 9},
		{ToGoalID: a, Amount: 1, EffectiveAt: input.AsOf, Sequence: 1},
		{ToGoalID: a, Amount: domain.MaxMoney, EffectiveAt: input.AsOf.Add(time.Nanosecond), Sequence: 8},
	}
	goals, err := SavingsBalances(t.Context(), input)
	if err != nil || goals[a] != 33 {
		t.Fatalf("goals = %v, %v", goals, err)
	}
	got, anchor, err := EstimatedBalance(t.Context(), input)
	if err != nil || got.Amount != 74 || *anchor != input.Anchor {
		t.Fatalf("estimated = %v, anchor = %v, %v", got, anchor, err)
	}
	out, err := CalculateContext(t.Context(), input)
	if err != nil || out.Summary.CurrentBalance.Amount != 74 || out.Days[0].ExpectedBalance.Amount != 74 {
		t.Fatalf("calendar = %+v, %v", out, err)
	}
	// A reconciliation absorbs the old debits in free funds only. The earlier
	// credits still make this allocation exceed the individual goal limit.
	input.Transfers = append(input.Transfers, domain.SavingsTransfer{ToGoalID: a, Amount: domain.MaxMoney - 32, EffectiveAt: input.AsOf, Sequence: 10})
	wantHistoryOverflow(t, input)
}

func wantHistoryOverflow(t *testing.T, input Input) {
	t.Helper()
	var de *domain.DomainError
	if got, err := SavingsBalances(t.Context(), input); got != nil || !errors.As(err, &de) || de.Code != "CALCULATION_OVERFLOW" || !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected calculation overflow, got %v", err)
	}
}

func TestSavingsHistoryChecksBothSidesAndIntermediateSums(t *testing.T) {
	const m = domain.MaxMoney
	now := at("2026-07-05T09:00:00Z")
	a, b, c, free := uuid.UUID{1}, uuid.UUID{2}, uuid.UUID{3}, uuid.Nil
	tr := func(seq int64, from, to uuid.UUID, amount int64) domain.SavingsTransfer {
		return domain.SavingsTransfer{FromGoalID: from, ToGoalID: to, Amount: amount, EffectiveAt: now, Sequence: seq}
	}
	for _, tt := range []struct {
		name      string
		initial   int64
		transfers []domain.SavingsTransfer
		overflow  bool
	}{
		{"source underflow", 0, []domain.SavingsTransfer{tr(1, a, b, m), tr(3, c, a, 1), tr(2, a, c, 1)}, true},
		{"destination overflow", 0, []domain.SavingsTransfer{tr(1, a, b, m), tr(3, b, c, 1), tr(2, c, b, 1)}, true},
		{"goal sum overflow", m, []domain.SavingsTransfer{tr(1, free, a, m), tr(2, free, b, 1), tr(3, b, free, 1)}, true},
		{"goal sum underflow", -m, []domain.SavingsTransfer{tr(1, a, b, m), tr(2, b, free, m), tr(3, b, c, 1), tr(4, c, free, 1), tr(5, free, c, 1)}, true},
		{"actual free underflow", -m, []domain.SavingsTransfer{tr(1, free, a, 1), tr(2, a, free, 1)}, true},
		{"actual free overflow", m, []domain.SavingsTransfer{tr(1, a, b, 1), tr(2, b, free, 1), tr(3, free, a, 1)}, true},
		{"simultaneous sides at maximum", m, []domain.SavingsTransfer{tr(1, free, a, m), tr(2, a, b, m), tr(3, b, free, m)}, false},
		{"simultaneous sides at minimum", -m, []domain.SavingsTransfer{tr(1, a, b, m), tr(2, b, free, m), tr(3, c, a, m)}, false},
		{"corrected past can be negative", 0, []domain.SavingsTransfer{tr(1, free, a, 1), tr(2, a, b, 2)}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := Input{AsOf: now, Transfers: tt.transfers, Anchors: []domain.BalanceAnchor{
				{AnchoredAt: now, Amount: domain.Rub(tt.initial)},
				{AnchoredAt: now, Amount: domain.Rub(0), Sequence: 10},
			}}
			if tt.overflow {
				wantHistoryOverflow(t, input)
			} else if _, err := SavingsBalances(t.Context(), input); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSavingsHistoryAndLegacyEstimateWithoutTransfers(t *testing.T) {
	input := baseInput("2026-07-04T12:00:00Z", "2026-07-01T08:00:00Z", 0, domain.MaxMoney, domain.HorizonEndOfMonth, "")
	// Full savings validation checks the old reserve even before the first
	// transfer. A regular estimate still uses just the latest segment.
	input.Anchors = []domain.BalanceAnchor{input.Anchor, {AnchoredAt: input.AsOf, Amount: domain.Rub(100)}}
	wantHistoryOverflow(t, input)
	if got, _, err := EstimatedBalance(t.Context(), input); err != nil || got.Amount != 100 {
		t.Fatalf("free balance: %v, %v", got, err)
	}
}

func TestSavingsHistoryRejectsInvalidTransfersAndCancellation(t *testing.T) {
	now := at("2026-07-01T12:00:00Z")
	a := uuid.UUID{1}
	for _, tr := range []domain.SavingsTransfer{
		{Amount: 1},
		{FromGoalID: a, ToGoalID: a, Amount: 1},
		{ToGoalID: a, Amount: -1},
		{ToGoalID: a, Amount: 0},
	} {
		input := Input{AsOf: now, Transfers: []domain.SavingsTransfer{tr}}
		if got, err := SavingsBalances(t.Context(), input); got != nil || !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid transfer %+v: %v, %v", tr, got, err)
		}
	}
	wantHistoryOverflow(t, Input{AsOf: now, Transfers: []domain.SavingsTransfer{{ToGoalID: a, Amount: domain.MaxMoney + 1}}})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := SavingsBalances(ctx, Input{AsOf: now}); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled history: %v, %v", got, err)
	}
}

func TestSavingsHistoryCapitalBeforeLaterCorrection(t *testing.T) {
	const m = domain.MaxMoney
	now := at("2026-07-01T12:00:00Z")
	input := Input{AsOf: now,
		Anchors: []domain.BalanceAnchor{
			{AnchoredAt: now, Amount: domain.Rub(m)},
			{AnchoredAt: now, Amount: domain.Rub(0), Sequence: 5},
		},
		Transfers: []domain.SavingsTransfer{{ToGoalID: uuid.UUID{1}, Amount: 1, EffectiveAt: now, Sequence: 1}},
	}
	income := domain.EventOccurrence{
		Kind: domain.EventKindIncome, Status: domain.OccurrenceConfirmed, Amount: domain.Rub(1), EffectiveAt: &now, Sequence: 2,
	}
	expense := income
	expense.Kind, expense.Sequence = domain.EventKindExpense, 3
	input.Occurrences = []domain.EventOccurrence{income, expense}
	// Free peaks at M, but capital reaches M+1 for one sequence.
	wantHistoryOverflow(t, input)
	input.Occurrences, input.LegacyFacts = []domain.EventOccurrence{expense}, []domain.EventOccurrence{income}
	wantHistoryOverflow(t, input)
	input.LegacyFacts[0].Status = domain.OccurrenceCancelled
	if _, err := SavingsBalances(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	// A new anchor can itself be the only point of overflow.
	input.Anchors = append(input.Anchors, domain.BalanceAnchor{AnchoredAt: now, Amount: domain.Rub(m), Sequence: 4})
	wantHistoryOverflow(t, input)
}

func TestSavingsHistoryMoscowMidnight(t *testing.T) {
	const m = domain.MaxMoney
	start := at("2026-07-01T07:00:00Z")
	midnight := at("2026-07-01T21:00:00Z")
	a, b := uuid.UUID{1}, uuid.UUID{2}
	input := Input{
		AsOf:     midnight.Add(-time.Nanosecond),
		Settings: domain.UserSettings{BaseDayCost: domain.Rub(1)},
		Anchors: []domain.BalanceAnchor{
			{AnchoredAt: start, Amount: domain.Rub(-m)},
			{AnchoredAt: midnight, Amount: domain.Rub(100), Sequence: 4},
		},
		Transfers: []domain.SavingsTransfer{
			{FromGoalID: a, ToGoalID: b, Amount: 1, EffectiveAt: start, Sequence: 1},
			{FromGoalID: b, Amount: 1, EffectiveAt: start, Sequence: 2},
		},
	}
	// Returning a positive goal can make G negative. Before midnight
	// estimated free is -M+1 and capital is -M. Today's budget is still open.
	goals, err := SavingsBalances(t.Context(), input)
	if err != nil || len(goals) != 2 || goals[a] != -1 || goals[b] != 0 {
		t.Fatalf("before midnight: %v, %v", goals, err)
	}
	input.AsOf = midnight
	wantHistoryOverflow(t, input) // Only the estimated capital is below -M.
	input.Transfers = input.Transfers[:1]
	wantHistoryOverflow(t, input) // Estimated free is now also below -M.
	input.Anchors = input.Anchors[:1]
	wantHistoryOverflow(t, input) // Same check at the end of an open segment.
	// A marked expense earlier on the anchor day absorbs its entire cost.
	earlier := start.Add(-time.Hour)
	input.Occurrences = []domain.EventOccurrence{{
		Kind: domain.EventKindExpense, Status: domain.OccurrenceConfirmed, EffectiveAt: &earlier,
		Amount: domain.Rub(1), CountsTowardDayBudget: true,
	}}
	if _, err := SavingsBalances(t.Context(), input); err != nil {
		t.Fatal(err)
	}
}

func TestSavingsHistoryEstimatedFreeBetweenPoints(t *testing.T) {
	const m = domain.MaxMoney
	start := at("2026-07-01T07:00:00Z")
	now := at("2026-07-06T10:00:00Z")
	a := uuid.UUID{1}
	input := Input{
		AsOf:      now,
		Anchor:    domain.BalanceAnchor{AnchoredAt: start, Amount: domain.Rub(-m + 9)},
		Settings:  domain.UserSettings{BaseDayCost: domain.Rub(1)},
		DayCosts:  []domain.DayCostVersion{{EffectiveFrom: date("2026-07-03"), Amount: domain.Rub(2)}},
		Overrides: []domain.DayCostOverride{{DateFrom: date("2026-07-04"), DateTo: date("2026-07-04"), DailyAmount: domain.Rub(3)}},
		Transfers: []domain.SavingsTransfer{
			{ToGoalID: a, Amount: 1, EffectiveAt: now, Sequence: 1},
			{FromGoalID: a, Amount: 1, EffectiveAt: now, Sequence: 2},
		},
	}
	// The completed days cost 1+1+2+3+2 = 9. Both estimates fit at
	// the end, but the transfer lowered estimated free to -M-1.
	wantHistoryOverflow(t, input)
	input.Anchor.Amount.Amount++
	if _, err := SavingsBalances(t.Context(), input); err != nil {
		t.Fatal(err)
	}
}

func TestSavingsHistoryBeforeFirstAnchor(t *testing.T) {
	a, b := uuid.UUID{1}, uuid.UUID{2}
	now := at("2026-07-01T12:00:00Z")
	input := Input{
		AsOf:      now,
		Transfers: []domain.SavingsTransfer{{FromGoalID: a, ToGoalID: b, Amount: 1, EffectiveAt: now, Sequence: 1}},
	}
	goals, err := SavingsBalances(t.Context(), input)
	if err != nil || goals[a] != -1 || goals[b] != 1 {
		t.Fatalf("without anchor: %v, %v", goals, err)
	}
	if _, _, err := EstimatedBalance(t.Context(), input); !errors.Is(err, domain.ErrAnchorRequired) {
		t.Fatalf("invented free balance: %v", err)
	}
	input.Transfers = append(input.Transfers, domain.SavingsTransfer{FromGoalID: a, ToGoalID: b, Amount: domain.MaxMoney, EffectiveAt: now, Sequence: 2})
	wantHistoryOverflow(t, input)
}

func BenchmarkSavingsBalancesSparseHistory(b *testing.B) {
	input := baseInput("9999-12-31T12:00:00Z", "0001-01-01T08:00:00Z", 10000, 1, domain.HorizonEndOfMonth, "")
	a, c := uuid.UUID{1}, uuid.UUID{2}
	for i := range 10000 {
		when := input.Anchor.AnchoredAt.AddDate(0, 0, 365*i)
		input.Transfers = append(input.Transfers, domain.SavingsTransfer{
			FromGoalID: a, ToGoalID: c, Amount: 1, EffectiveAt: when, Sequence: int64(i + 1),
		})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := SavingsBalances(b.Context(), input); err != nil {
			b.Fatal(err)
		}
	}
}
