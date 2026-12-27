package forecast

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func TestReservePeriodsMatchDayCostWithOverlappingRules(t *testing.T) {
	start := date("2024-02-25")
	day := start.AddDays
	now := day(14).Time()
	override := func(first, last int, priority int64, created time.Duration, id byte, cost int64) domain.DayCostOverride {
		return domain.DayCostOverride{
			DateFrom: day(first), DateTo: day(last), Priority: priority,
			CreatedAt: now.Add(created), ID: uuid.UUID{id}, DailyAmount: domain.Rub(cost),
		}
	}
	input := Input{
		AsOf: now, Settings: domain.UserSettings{BaseDayCost: domain.Rub(9)},
		DayCosts: []domain.DayCostVersion{
			{ID: 6, EffectiveFrom: day(11), Amount: domain.Rub(0)},
			{ID: 3, EffectiveFrom: day(-1), Amount: domain.Rub(13)},
			{ID: 1, EffectiveFrom: day(-3), Amount: domain.Rub(11)},
			{ID: 4, EffectiveFrom: day(4), Amount: domain.Rub(14)},
			{ID: 2, EffectiveFrom: day(-1), Amount: domain.Rub(12)},
			{ID: 7, EffectiveFrom: day(12), Amount: domain.Rub(99)},
		},
		Overrides: []domain.DayCostOverride{
			override(2, 5, 1, 2, 4, 120),
			override(1, 3, 2, 0, 5, 0),   // Wins by priority, including on the end date.
			override(4, 4, 1, 2, 8, 130), // Wins by UUID at equal time.
			override(0, 7, 1, 1, 3, 110),
			override(2, 2, 1, 4, 9, 10),  // Expires while hidden by a stronger rule.
			override(5, 5, 1, 2, 4, 140), // Complete tie keeps the first entry.
		},
	}
	marked := map[int]int64{4: 60, 5: 150}
	for offset, amount := range marked {
		when := day(offset).Time()
		input.Occurrences = append(input.Occurrences, domain.EventOccurrence{
			Status: domain.OccurrenceConfirmed, EffectiveAt: &when, Kind: domain.EventKindExpense,
			CountsTowardDayBudget: true, Amount: domain.Rub(amount),
		})
	}
	wantRates := []int64{9, 11, 11, 13, 110, 0, 0, 0, 130, 120, 110, 110, 14, 14, 14, 0, 99}
	// Starting inside an overlap must pick up all still-active rules and
	// restore the correct rate after their respective end dates.
	for first := -4; first <= 12; first++ {
		periods, err := reservePeriods(t.Context(), input, day(first), day(12))
		if err != nil {
			t.Fatal(err)
		}
		for i := first; i <= 12; i++ {
			rate := dayCost(day(i), input).Amount
			if rate != wantRates[i+4] {
				t.Fatalf("dayCost on %s = %d, want %d", day(i), rate, wantRates[i+4])
			}
			want := max(rate-marked[i], 0)
			got, err := periods.accrue(t.Context(), 0, day(i+1))
			if err != nil || got != want {
				t.Fatalf("from %s, day %s: reserve = %d, %v, want %d", day(first), day(i), got, err, want)
			}
		}
	}
}

func TestReservePeriodsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d := date("2026-07-01")
	for _, input := range []Input{
		{DayCosts: []domain.DayCostVersion{{EffectiveFrom: d}}},
		{Overrides: []domain.DayCostOverride{{DateFrom: d, DateTo: d}}},
	} {
		if got, err := reservePeriods(ctx, input, d, d); !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("cancelled reserve = %v, %v", got, err)
		}
	}
}

func BenchmarkSavingsBalancesDailyRates(b *testing.B) {
	start := date("2016-01-01")
	const days = 3650
	versions := make([]domain.DayCostVersion, days)
	overrides := make([]domain.DayCostOverride, days)
	for i := range days {
		d := start.AddDays(i)
		versions[i] = domain.DayCostVersion{ID: int64(i + 1), EffectiveFrom: d, Amount: domain.Rub(int64(i))}
		overrides[i] = domain.DayCostOverride{DateFrom: d, DateTo: d, Priority: int64(i + 1), DailyAmount: domain.Rub(int64(i))}
	}
	for _, tt := range []struct {
		name  string
		input Input
	}{
		{"versions", Input{DayCosts: versions}},
		{"overrides", Input{Overrides: overrides}},
	} {
		b.Run(tt.name, func(b *testing.B) {
			input := tt.input
			input.Anchor = domain.BalanceAnchor{AnchoredAt: start.Time(), Amount: domain.Rub(100)}
			input.AsOf = start.AddDays(days).Time()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := SavingsBalances(b.Context(), input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
