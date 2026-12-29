// Package analytics builds a read-only monthly report from one owner's snapshot.
package analytics

import (
	"cmp"
	"context"
	"math/big"
	"slices"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

type Report struct {
	Month       string     `json:"month"`
	Today       string     `json:"today"`
	Through     string     `json:"through"`
	Days        int        `json:"days"`
	Income      int64      `json:"income_kopecks"`
	Expenses    int64      `json:"expenses_kopecks"`
	Daily       *int64     `json:"daily_kopecks"`
	Surplus     int64      `json:"surplus_kopecks"`
	SavingsRate *string    `json:"savings_percent"`
	Plan        Plan       `json:"plan"`
	Categories  []Category `json:"categories"`
	Largest     []Purchase `json:"largest"`
	Trend       []Month    `json:"trend"`
}

type Plan struct {
	Income      int64   `json:"income_kopecks"`
	Expenses    int64   `json:"expenses_kopecks"`
	Compared    int     `json:"compared"`
	Matched     int     `json:"matched"`
	WithoutPlan int     `json:"without_plan"`
	Accuracy    *string `json:"accuracy_percent"`
}

type Category struct {
	Name    string `json:"name"`
	Amount  int64  `json:"amount_kopecks"`
	Percent string `json:"percent"`
}

type Purchase struct {
	Date     string `json:"date"`
	Category string `json:"category"`
	Comment  string `json:"comment"`
	Amount   int64  `json:"amount_kopecks"`
}

type Month struct {
	Month    string `json:"month"`
	Expenses int64  `json:"expenses_kopecks"`
	Capital  *int64 `json:"capital_kopecks"`
	InGoals  int64  `json:"in_goals_kopecks"`
}

// The ratio may exceed the safe JSON integer range, e.g. one kopeck
// of income and MaxMoney spent. Round only when formatting the ratio.
func percent(value, total int64) *string {
	if total == 0 {
		return nil
	}
	x := big.NewRat(value, total)
	s := x.Mul(x, big.NewRat(100, 1)).FloatString(1)
	if s == "-0.0" {
		s = "0.0"
	}
	return &s
}

func Calculate(ctx context.Context, s domain.FinancialSnapshot, now time.Time, month string) (Report, error) {
	today := domain.DateFromTime(now)
	if month == "" {
		month = today.String()[:7]
	}
	first, err := domain.ParseDate(month + "-01")
	if err != nil || first.After(today) {
		return Report{}, domain.Validation("month", "expected YYYY-MM no later than the current month")
	}
	end := domain.DateFromTime(first.Time().AddDate(0, 1, -1))
	through := end
	if today.Before(end) {
		through = today
	}
	r := Report{Month: month, Today: today.String(), Through: through.String(), Days: through.Day,
		Categories: []Category{}, Largest: []Purchase{}}
	input := forecast.FromSnapshot(s, now)
	if err := r.Plan.scheduled(ctx, input, first, end); err != nil {
		return Report{}, err
	}
	for offset := -5; offset <= 0; offset++ {
		start := first.Time().AddDate(0, offset, 0)
		if start.Year() < 1 {
			continue
		}
		row, err := balances(ctx, input, start)
		if err != nil {
			return Report{}, err
		}
		r.Trend = append(r.Trend, row)
	}
	if err := r.collect(ctx, s, now); err != nil {
		return Report{}, err
	}
	return r, nil
}

// Re-expand just the plan, including paid items on their scheduled dates.
// A range belongs to the month in which it starts. Ignore ongoing ranges.
func (p *Plan) scheduled(ctx context.Context, input forecast.Input, first, last domain.CalendarDate) error {
	input.RangeFrom, input.RangeTo = first, last
	states := input.Occurrences
	input.Occurrences, input.LegacyFacts = nil, nil
	for _, o := range states {
		if err := ctx.Err(); err != nil {
			return err
		}
		if o.Status == domain.OccurrenceCancelled {
			input.Occurrences = append(input.Occurrences, o)
		}
	}
	days, err := forecast.OperationDays(ctx, input)
	if err != nil {
		return err
	}
	for _, day := range days.Days {
		for _, o := range day.Events {
			if err := ctx.Err(); err != nil {
				return err
			}
			if o.Status != domain.OccurrencePlanned {
				continue
			}
			total := &p.Expenses
			if o.Kind == domain.EventKindIncome {
				total = &p.Income
			}
			*total, err = domain.AddMoney(*total, o.Amount.Amount)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Plan) compare(index domain.OperationIndex, o domain.EventOccurrence, date domain.CalendarDate) {
	plan, found := index.Plan(o.OperationKey())
	if !found || o.SeriesDeleted || plan.Kind != o.Kind {
		p.WithoutPlan++
		return
	}
	p.Compared++
	start, end := plan.PlanDate(), plan.PlanDate()
	if plan.DateTo != nil {
		end = *plan.DateTo
	}
	low, high := plan.Amount.Amount, plan.Amount.Amount
	if plan.AmountMin != nil {
		low = plan.AmountMin.Amount
	}
	if !date.Before(start) && !date.After(end) && o.Amount.Amount >= low && o.Amount.Amount <= high {
		p.Matched++
	}
}

func (r *Report) collect(ctx context.Context, s domain.FinancialSnapshot, now time.Time) error {
	months := make(map[string]*Month)
	for i := range r.Trend {
		months[r.Trend[i].Month] = &r.Trend[i]
	}
	names := make(map[uuid.UUID]string)
	for _, c := range s.Categories {
		names[c.ID] = c.Name
	}
	byCategory := make(map[string]int64)
	index := domain.NewOperationIndex(s.Events, s.OperationExceptions, func(yield func(domain.OperationKey) bool) {
		for _, o := range s.Occurrences {
			if !yield(o.OperationKey()) {
				return
			}
		}
	})
	for _, list := range [][]domain.EventOccurrence{s.Occurrences, s.LegacyFacts} {
		for _, o := range list {
			if err := ctx.Err(); err != nil {
				return err
			}
			if o.Status != domain.OccurrenceConfirmed || o.EffectiveAt == nil || o.EffectiveAt.After(now) {
				continue
			}
			day := domain.DateFromTime(*o.EffectiveAt)
			row := months[day.String()[:7]]
			if row == nil {
				continue
			}
			var err error
			if o.Kind == domain.EventKindIncome {
				if row.Month == r.Month {
					r.Income, err = domain.AddMoney(r.Income, o.Amount.Amount)
					if err != nil {
						return err
					}
				}
				continue
			}
			row.Expenses, err = domain.AddMoney(row.Expenses, o.Amount.Amount)
			if err != nil {
				return err
			}
			if row.Month != r.Month {
				continue
			}
			name := "Без категории"
			if o.CategoryID != nil && names[*o.CategoryID] != "" {
				name = names[*o.CategoryID]
			}
			byCategory[name], err = domain.AddMoney(byCategory[name], o.Amount.Amount)
			if err != nil {
				return err
			}
			r.Plan.compare(index, o, day)
			r.addPurchase(Purchase{day.String(), name, o.Comment, o.Amount.Amount})
		}
	}
	r.Expenses = months[r.Month].Expenses
	for name, amount := range byCategory {
		r.Categories = append(r.Categories, Category{name, amount, *percent(amount, r.Expenses)})
	}
	slices.SortFunc(r.Categories, func(a, b Category) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.Name, b.Name))
	})
	if r.Expenses > 0 {
		n := int64(r.Days)
		average := r.Expenses / n
		if 2*(r.Expenses%n) >= n {
			average++
		}
		r.Daily = &average
	}
	var err error
	r.Surplus, err = domain.AddMoney(r.Income, -r.Expenses)
	if err != nil {
		return err
	}
	r.SavingsRate = percent(r.Surplus, r.Income)
	r.Plan.Accuracy = percent(int64(r.Plan.Matched), int64(r.Plan.Compared))
	return ctx.Err()
}

func (r *Report) addPurchase(item Purchase) {
	const limit = 5
	i, _ := slices.BinarySearchFunc(r.Largest, item, func(a, b Purchase) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(b.Date, a.Date),
			cmp.Compare(a.Comment, b.Comment), cmp.Compare(a.Category, b.Category))
	})
	if i < limit {
		r.Largest = slices.Insert(r.Largest, i, item)
		if len(r.Largest) > limit {
			r.Largest = r.Largest[:limit]
		}
	}
}
