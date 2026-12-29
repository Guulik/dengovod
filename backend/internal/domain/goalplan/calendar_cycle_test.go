package goalplan_test

import (
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/goalplan"
)

// A full Gregorian cycle includes the leap year 2000 and three skipped leap years.
// Exercise both sides of each anniversary, including month ends, with the largest gap.
func TestSavingsCalendarCycle(t *testing.T) {
	if testing.Short() {
		t.Skip("full 400-year cycle")
	}
	checked := 0
	for year := 2000; year < 2400; year++ {
		for month := time.January; month <= time.December; month++ {
			for _, day := range []int{1, 28, 29, 30, 31} {
				start := time.Date(year, month, day, 12, 0, 0, 0, domain.Moscow)
				if start.Month() != month {
					continue
				}
				for _, n := range []int{1, 2, 6, 12, 24} {
					// Walk actual days of the destination month independently of the production count.
					due := time.Date(year, month+time.Month(n), 1, 12, 0, 0, 0, domain.Moscow)
					for due.Day() < day && due.AddDate(0, 0, 1).Month() == due.Month() {
						due = due.AddDate(0, 0, 1)
					}
					for _, shift := range []int{-1, 0, 1} {
						count := n
						if shift < 0 {
							count--
						}
						checkAnniversary(t, domain.DateFromTime(start), domain.DateFromTime(due.AddDate(0, 0, shift)), count)
						checked++
					}
				}
			}
		}
	}
	t.Logf("checked %d calendar scenarios", checked)
}

func checkAnniversary(t *testing.T, start, end domain.CalendarDate, count int) {
	maximum := int64(domain.MaxMoney)
	result, err := goalplan.Calculate(goalplan.Input{
		Created: start, Today: start, Balance: -maximum, Target: &maximum, Monthly: &maximum, Deadline: &end,
	})
	if err != nil {
		t.Fatalf("%v to %v: %v", start, end, err)
	}
	if len(result.Projections) != 3 || result.Projections[2].Amount != 23*maximum {
		t.Fatalf("%v to %v: projections %+v", start, end, result.Projections)
	}
	for _, estimate := range []*goalplan.Estimate{result.FromToday, result.FromCreation} {
		if estimate == nil || estimate.Contributions != count {
			t.Fatalf("%v to %v: got %+v, want %d available dates", start, end, estimate, count)
		}
		if count == 0 {
			if estimate.Status != "lump_sum" || estimate.Monthly != nil {
				t.Fatalf("%v to %v: expected one-off payment, got %+v", start, end, estimate)
			}
			continue
		}
		// One kopeck less per month must leave a shortfall.
		if estimate.Monthly == nil || *estimate.Monthly*int64(count) < estimate.Remaining ||
			(*estimate.Monthly-1)*int64(count) >= estimate.Remaining {
			t.Fatalf("%v to %v: invalid rounded payment for %+v", start, end, estimate)
		}
	}
}
