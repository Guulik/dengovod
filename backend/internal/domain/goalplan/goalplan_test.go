package goalplan

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func date(value string) domain.CalendarDate {
	d, err := domain.ParseDate(value)
	if err != nil {
		panic(err)
	}
	return d
}

func calculate(t *testing.T, input Input) Result {
	t.Helper()
	result, err := Calculate(input)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestProjections(t *testing.T) {
	start := date("2027-04-01")
	for _, tc := range []struct {
		balance, monthly        int64
		six, twelve, twentyFour int64
	}{
		{2_000_000, 5_000_000, 32_000_000, 62_000_000, 122_000_000},
		{1_000_000, 5_000_000, 31_000_000, 61_000_000, 121_000_000},
		{-7_000_000, 1_000_000, -1_000_000, 5_000_000, 17_000_000},
		{domain.MaxMoney, domain.MaxMoney, 7 * domain.MaxMoney, 13 * domain.MaxMoney, 225_179_981_368_524_775},
	} {
		got := calculate(t, Input{
			Created: start, Today: start, Balance: tc.balance, Monthly: &tc.monthly,
			Target: new(int64(25_000_000)), Deadline: new(date("2027-07-01")),
		})
		want := []Projection{{6, tc.six}, {12, tc.twelve}, {24, tc.twentyFour}}
		if !slices.Equal(got.Projections, want) {
			t.Errorf("balance %d, monthly %d: got %v, want %v", tc.balance, tc.monthly, got.Projections, want)
		}
	}
}

func TestIndependentSettings(t *testing.T) {
	start := date("2027-04-01")
	for _, input := range []Input{
		{Created: start, Today: start, Monthly: new(int64(1)), Deadline: &start},
		{Created: start, Today: start, Monthly: new(int64(1)), Target: new(int64(100))},
		{Created: start, Today: start, Monthly: new(int64(1))},
	} {
		got := calculate(t, input)
		if got.FromCreation != nil || got.FromToday != nil || !slices.Equal(got.Projections, []Projection{{6, 6}, {12, 12}, {24, 24}}) {
			t.Fatalf("incomplete deadline calculation affected projections: %+v", got)
		}
	}
	input := Input{Created: start, Today: start}
	if got := calculate(t, input); !reflect.DeepEqual(got, Result{Projections: []Projection{}}) {
		t.Fatalf("cleared settings: %+v", got)
	}
}

func TestTwoStartingPoints(t *testing.T) {
	input := Input{
		Created: date("2027-01-01"), Today: date("2027-04-01"),
		Balance: 12_000_000, Deadline: new(date("2027-07-01")),
	}
	for _, tc := range []struct{ target, original, current int64 }{
		{30_000_000, 5_000_000, 6_000_000},
		{36_000_000, 6_000_000, 8_000_000},
	} {
		input.Target = &tc.target
		got := calculate(t, input)
		want := Result{
			Projections:  []Projection{},
			FromCreation: &Estimate{input.Created, 6, tc.target, &tc.original, "monthly"},
			FromToday:    &Estimate{input.Today, 3, tc.target - input.Balance, &tc.current, "monthly"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("target %d: creation %+v, today %+v, projections %v", tc.target, got.FromCreation, got.FromToday, got.Projections)
		}
	}
}

func TestDeadlineStatus(t *testing.T) {
	input := Input{
		Created: date("2027-05-01"), Deadline: new(date("2027-07-01")), Target: new(int64(1_000_000)),
	}
	for _, tc := range []struct {
		today     string
		balance   int64
		status    string
		count     int
		remaining int64
		monthly   *int64
	}{
		{"2027-05-01", -200_000, "monthly", 2, 1_200_000, new(int64(600_000))},
		{"2027-06-20", 400_000, "lump_sum", 0, 600_000, nil},
		{"2027-07-01", 400_000, "due_today", 0, 600_000, nil},
		{"2027-07-02", 400_000, "overdue", 0, 600_000, nil},
		{"2027-07-02", 1_000_000, "reached", 0, 0, new(int64)},
		{"2027-07-01", 1_100_000, "reached", 0, 0, new(int64)},
		{"2027-05-01", 1_000_000, "reached", 2, 0, new(int64)},
	} {
		input.Today, input.Balance = date(tc.today), tc.balance
		got := calculate(t, input)
		original := &Estimate{input.Created, 2, 1_000_000, new(int64(500_000)), "monthly"}
		current := &Estimate{input.Today, tc.count, tc.remaining, tc.monthly, tc.status}
		if !reflect.DeepEqual(got.FromCreation, original) || !reflect.DeepEqual(got.FromToday, current) {
			t.Errorf("today %s balance %d: creation %+v, today %+v", tc.today, tc.balance, got.FromCreation, got.FromToday)
		}
	}
}

func TestLastContributionAfterRounding(t *testing.T) {
	start := date("2027-04-01")
	input := Input{Created: start, Today: start, Deadline: new(date("2027-07-01")), Target: new(int64(10_000))}
	initial := calculate(t, input).FromToday
	if initial.Contributions != 3 || initial.Monthly == nil || *initial.Monthly != 3_334 {
		t.Fatalf("expected three dates at 33.34 RUB: %+v", initial)
	}
	input.Balance = 2 * *initial.Monthly
	input.Today = date("2027-06-01")
	final := calculate(t, input).FromToday
	if final.Contributions != 1 || final.Remaining != 3_332 || final.Monthly == nil || *final.Monthly != 3_332 {
		t.Fatalf("expected 33.32 RUB remaining: %+v", final)
	}
}

func TestCalendarAndRounding(t *testing.T) {
	for _, tc := range []struct {
		start, deadline          string
		count                    int
		balance, target, monthly int64
	}{
		{"2027-01-31", "2027-03-30", 1, 0, 60_000, 60_000},
		{"2027-01-31", "2027-03-31", 2, 0, 60_000, 30_000},
		{"2028-01-31", "2028-02-29", 1, 0, 20_000, 20_000},
		{"2028-02-29", "2029-02-28", 12, 0, 12, 1},
		{"2027-12-30", "2028-03-30", 3, 0, 1, 1},
		{"0001-01-01", "9999-12-31", 119987, 0, 1, 1},
		{"2027-12-31", "2028-01-31", 1, -domain.MaxMoney, domain.MaxMoney, 18_014_398_509_481_982},
	} {
		start := date(tc.start)
		got := calculate(t, Input{
			Created: start, Today: start, Deadline: new(date(tc.deadline)), Target: &tc.target, Balance: tc.balance,
		}).FromToday
		if got.Contributions != tc.count || got.Monthly == nil || *got.Monthly != tc.monthly || got.Status != "monthly" {
			t.Errorf("%s to %s: got %+v, want %d dates at %d", tc.start, tc.deadline, got, tc.count, tc.monthly)
		}
	}
}

func TestDeadlineBeforeFirstContribution(t *testing.T) {
	start := date("2028-01-31")
	for deadline, status := range map[string]string{
		"2028-01-31": "due_today",
		"2028-02-28": "lump_sum",
	} {
		got := calculate(t, Input{Created: start, Today: start, Deadline: new(date(deadline)), Target: new(int64(1))})
		want := &Estimate{start, 0, 1, nil, status}
		if !reflect.DeepEqual(got.FromCreation, want) || !reflect.DeepEqual(got.FromToday, want) {
			t.Fatalf("deadline %s: %+v, %+v", deadline, got.FromCreation, got.FromToday)
		}
	}
}

func TestValidationBeforeCalculation(t *testing.T) {
	start := date("2027-01-01")
	for _, tc := range []struct {
		field  string
		change func(*Input)
	}{
		{"created_date", func(i *Input) { i.Created = domain.CalendarDate{} }},
		{"today", func(i *Input) { i.Today.Year = 10000 }},
		{"today", func(i *Input) { i.Today = start.AddDays(-1) }},
		{"deadline", func(i *Input) { i.Deadline = new(start.AddDays(-1)) }},
		{"deadline", func(i *Input) { i.Deadline = &domain.CalendarDate{Year: 2027, Month: 2, Day: 29} }},
		{"balance_kopecks", func(i *Input) { i.Balance = -domain.MaxMoney - 1 }},
		{"balance_kopecks", func(i *Input) { i.Balance = domain.MaxMoney + 1 }},
		{"balance_kopecks", func(i *Input) { i.Balance = math.MinInt64 }},
		{"target_kopecks", func(i *Input) { i.Target = new(int64) }},
		{"target_kopecks", func(i *Input) { i.Target = new(domain.MaxMoney + 1) }},
		{"monthly_kopecks", func(i *Input) { i.Monthly = new(int64) }},
		{"monthly_kopecks", func(i *Input) { i.Monthly = new(int64(-1)) }},
		{"monthly_kopecks", func(i *Input) { i.Monthly = new(domain.MaxMoney + 1) }},
	} {
		input := Input{Created: start, Today: start, Deadline: &start, Target: new(int64(1)), Monthly: new(int64(1))}
		tc.change(&input)
		got, err := Calculate(input)
		var validation *domain.DomainError
		if !errors.Is(err, domain.ErrValidation) || !errors.As(err, &validation) || validation.Field != tc.field || !reflect.DeepEqual(got, Result{}) {
			t.Errorf("invalid %s: result %+v, error %+v", tc.field, got, err)
		}
	}
}
