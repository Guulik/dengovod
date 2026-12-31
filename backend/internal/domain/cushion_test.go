package domain

import (
	"errors"
	"math"
	"testing"
)

func TestCalculateCushion(t *testing.T) {
	// A zero in the last three columns means the field must be absent (nil).
	for _, tc := range []struct {
		reserve, expenses, days, current, next, remaining int64
	}{
		{0, 31, 0, 0, 7, 8},
		{7, 31, 6, 0, 7, 1},
		{7, 30, 7, 7, 30, 23},
		{60_000_000, 15_000_000, 120, 90, 180, 30_000_000},
		{14_999_999, 15_000_000, 29, 7, 30, 1},
		{15_000_000, 15_000_000, 30, 30, 90, 30_000_000},
		{89, 30, 89, 30, 90, 1},
		{90, 30, 90, 90, 180, 90},
		{179, 30, 179, 90, 180, 1},
		{180, 30, 180, 180, 0, 0},
		{MaxMoney, 1, 270215977642229730, 180, 0, 0},
		{MaxMoney, MaxMoney, 30, 30, 90, 18014398509481982},
	} {
		got, err := CalculateCushion(tc.reserve, tc.expenses)
		if err != nil {
			t.Fatal(err)
		}
		if got.FullDays != tc.days {
			t.Errorf("%+v: got %d days", tc, got.FullDays)
		}
		check := func(field string, value *int64, want int64) {
			t.Helper()
			if (value == nil) != (want == 0) || value != nil && *value != want {
				t.Errorf("%+v: incorrect %s", tc, field)
			}
		}
		check("current milestone", got.CurrentMilestone, tc.current)
		check("next milestone", got.NextMilestone, tc.next)
		check("remaining kopecks", got.RemainingKopecks, tc.remaining)
	}
}

func TestCalculateCushionRejectsInvalidAmounts(t *testing.T) {
	for _, tc := range [][2]int64{
		{-1, 1}, {0, -1}, {1, 0}, {MaxMoney + 1, 1}, {1, MaxMoney + 1},
		{math.MinInt64, 1}, {math.MaxInt64, 1}, {1, math.MaxInt64},
	} {
		result, err := CalculateCushion(tc[0], tc[1])
		if !errors.Is(err, ErrValidation) || result != (CushionEstimate{}) {
			t.Errorf("expected rejection for %v, got %+v, %v", tc, result, err)
		}
	}
}
