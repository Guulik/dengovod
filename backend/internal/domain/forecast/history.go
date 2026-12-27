package forecast

import (
	"container/heap"
	"context"
	"sort"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

// EstimatedBalance keeps the stored ledger intact and subtracts only the
// unspent budgets of completed Moscow days since the latest reconciliation.
// Today's budget belongs to the forecast until the next local midnight.
func EstimatedBalance(ctx context.Context, input Input) (domain.Money, *domain.BalanceAnchor, error) {
	raw, anchor, err := ActualBalance(ctx, input)
	if err != nil {
		return domain.Money{}, nil, err
	}
	amount, err := estimateThrough(ctx, input, raw.Amount, anchor, domain.DateFromTime(input.AsOf).AddDays(-1))
	if err != nil {
		return domain.Money{}, nil, err
	}
	return domain.Rub(amount), anchor, nil
}

func estimateThrough(ctx context.Context, input Input, raw int64, anchor *domain.BalanceAnchor, through domain.CalendarDate) (int64, error) {
	reserve, err := reserveBetween(ctx, input, domain.DateFromTime(anchor.AnchoredAt), through)
	if err != nil {
		return 0, err
	}
	return domain.AddMoney(raw, -reserve)
}

// historicalGap represents invisible past days without expanding recurrences
// or walking calendar days. Overdue plans have no financial effect. A control
// point resets earlier effects; remaining reserve is integrated between the
// finite dates on which base costs, overrides or marked actual spending change.
func historicalGap(ctx context.Context, input Input, ledger []ledgerPoint, from, to domain.CalendarDate) (transform, error) {
	result := transform{}
	if to.Before(from) {
		return result, nil
	}
	start, end := from.Time(), to.AddDays(1).Time()
	first := sort.Search(len(ledger), func(i int) bool { return !ledger[i].at.Before(start) })
	stop := sort.Search(len(ledger), func(i int) bool { return !ledger[i].at.Before(end) })
	lastAnchor := -1
	for i := first; i < stop; i++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if ledger[i].anchor != nil {
			lastAnchor = i
		}
	}
	if lastAnchor >= 0 {
		result = transform{true, ledger[lastAnchor].amount}
		from = domain.DateFromTime(ledger[lastAnchor].at)
		first = lastAnchor + 1
	}
	for i := first; i < stop; i++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		var err error
		result.value, err = domain.AddMoney(result.value, ledger[i].amount)
		if err != nil {
			return transform{}, err
		}
	}
	reserve, err := reserveBetween(ctx, input, from, to)
	if err != nil {
		return transform{}, err
	}
	result.value, err = domain.AddMoney(result.value, -reserve)
	return result, err
}

func reserveBetween(ctx context.Context, input Input, from, to domain.CalendarDate) (int64, error) {
	periods, err := reservePeriods(ctx, input, from, to)
	if err != nil {
		return 0, err
	}
	return periods.accrue(ctx, 0, to.AddDays(1))
}

// Split only on changes in the remaining daily cost. A caller replaying
// several anchor segments can consume these periods in chronological order.
type reservePeriod struct {
	from, until domain.CalendarDate
	cost        int64
}

type reserveTimeline []reservePeriod

// The highest-priority override wins until its inclusive end. Lower-priority
// expired entries can stay in the heap until they reach the top.
type overrideHeap struct {
	rules   []domain.DayCostOverride
	indices []int
}

func (h overrideHeap) Len() int { return len(h.indices) }
func (h overrideHeap) Less(i, j int) bool {
	a, b := h.indices[i], h.indices[j]
	if order := compareOverrides(&h.rules[a], &h.rules[b]); order != 0 {
		return order > 0
	}
	return a < b // Like DayCost, keep the first rule in a complete tie.
}
func (h overrideHeap) Swap(i, j int) { h.indices[i], h.indices[j] = h.indices[j], h.indices[i] }
func (h *overrideHeap) Push(x any)   { h.indices = append(h.indices, x.(int)) }
func (h *overrideHeap) Pop() any {
	last := h.Len() - 1
	index := h.indices[last]
	h.indices = h.indices[:last]
	return index
}

func (h *overrideHeap) dayCost(ctx context.Context, day domain.CalendarDate, starts []int, base int64) (int64, error) {
	for h.Len() > 0 && h.rules[h.indices[0]].DateTo.Before(day) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		heap.Pop(h)
	}
	for _, index := range starts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		heap.Push(h, index)
	}
	if h.Len() == 0 {
		return base, nil
	}
	return h.rules[h.indices[0]].DailyAmount.Amount, nil
}

func reservePeriods(ctx context.Context, input Input, from, to domain.CalendarDate) (reserveTimeline, error) {
	if to.Before(from) {
		return nil, nil
	}
	// Group changes by date, folding earlier versions and active overrides
	// into the first day. Each rule is visited once, even for long histories.
	type boundary struct {
		version *domain.DayCostVersion
		starts  []int
		marked  daySum
	}
	end := to.AddDays(1)
	boundaries := map[domain.CalendarDate]*boundary{from: {}, end: {}}
	change := func(date domain.CalendarDate) *boundary {
		if date.Before(from) {
			date = from
		}
		if boundaries[date] == nil {
			boundaries[date] = &boundary{}
		}
		return boundaries[date]
	}
	for i := range input.DayCosts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := &input.DayCosts[i]
		if !v.EffectiveFrom.After(to) {
			b := change(v.EffectiveFrom)
			if laterVersion(v, b.version) {
				b.version = v
			}
		}
	}
	for i, override := range input.Overrides {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if override.DateTo.Before(from) || override.DateFrom.After(to) || override.DateTo.Before(override.DateFrom) {
			continue
		}
		b := change(override.DateFrom)
		b.starts = append(b.starts, i)
		if override.DateTo.Before(to) {
			change(override.DateTo.AddDays(1))
		}
	}
	for _, o := range input.Occurrences {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if o.Status != domain.OccurrenceConfirmed || o.EffectiveAt == nil || o.EffectiveAt.After(input.AsOf) || o.Kind != domain.EventKindExpense || !o.CountsTowardDayBudget {
			continue
		}
		date := domain.DateFromTime(*o.EffectiveAt)
		if date.Before(from) || date.After(to) {
			continue
		}
		b := change(date)
		b.marked.add(o.Amount.Amount)
		if b.marked.err != nil && date != input.exhaustedBudgetDay {
			return nil, b.marked.err
		}
		change(date.AddDays(1))
	}
	dates := make([]domain.CalendarDate, 0, len(boundaries))
	for date := range boundaries {
		dates = append(dates, date)
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
	base := input.Settings.BaseDayCost.Amount
	active := &overrideHeap{rules: input.Overrides}
	periods := make(reserveTimeline, 0, len(dates)-1)
	for i := 0; i+1 < len(dates); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		day := dates[i]
		b := boundaries[day]
		if b.version != nil {
			base = b.version.Amount.Amount
		}
		cost, err := active.dayCost(ctx, day, b.starts, base)
		if err != nil {
			return nil, err
		}
		periods = append(periods, reservePeriod{day, dates[i+1], b.marked.reserve(domain.Rub(cost))})
	}
	return periods, nil
}

// accrue consumes completed days strictly before until, adding them to the
// reserve accumulated since the last anchor.
func (periods *reserveTimeline) accrue(ctx context.Context, total int64, until domain.CalendarDate) (int64, error) {
	for len(*periods) > 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		p := &(*periods)[0]
		if !p.from.Before(until) {
			break
		}
		end := p.until
		if until.Before(end) {
			end = until
		}
		days := domain.DaysBetween(p.from, end)
		if p.cost > 0 && days > domain.MaxMoney/p.cost {
			return 0, domain.CalculationOverflow()
		}
		var err error
		total, err = domain.AddMoney(total, p.cost*days)
		if err != nil {
			return 0, err
		}
		p.from = end
		if end == p.until {
			*periods = (*periods)[1:]
		}
	}
	return total, nil
}
