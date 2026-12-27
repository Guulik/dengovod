package forecast

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"sort"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Input struct {
	Revision            int64
	OperationExceptions []domain.OperationException
	Anchor              domain.BalanceAnchor
	Anchors             []domain.BalanceAnchor
	Settings            domain.UserSettings
	Events              []domain.FinancialEvent
	Occurrences         []domain.EventOccurrence
	LegacyFacts         []domain.EventOccurrence
	Transfers           []domain.SavingsTransfer
	Overrides           []domain.DayCostOverride
	DayCosts            []domain.DayCostVersion
	RangeFrom, RangeTo  domain.CalendarDate
	AsOf                time.Time
}
type Output struct {
	Revision int64
	Days     []domain.DayProjection
	Summary  *domain.ForecastSummary
	Anchor   *domain.BalanceAnchor
}

const MaxForecastDays = 3660
const maxExpandedOccurrences = 200000

func forecastLimit(today domain.CalendarDate) domain.CalendarDate {
	limit := today.AddDays(MaxForecastDays)
	if limit.Year > 9999 {
		return domain.CalendarDate{Year: 9999, Month: 12, Day: 31}
	}
	return limit
}

func expand(ctx context.Context, events []domain.FinancialEvent, index domain.OperationIndex, from, to domain.CalendarDate) (map[string][]domain.EventOccurrence, error) {
	result := map[string][]domain.EventOccurrence{}
	count := 0
	for _, event := range events {
		for cursor := from; !cursor.After(to); {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			d, ok := domain.NextOccurrence(event.Recurrence, cursor)
			if !ok || d.After(to) {
				break
			}
			if o, active := index.ScheduledPlan(event, d); active {
				count++
				if count > maxExpandedOccurrences {
					return nil, domain.Validation("range", "calculation contains too many occurrences")
				}
				result[d.String()] = append(result[d.String()], o)
			}
			if d.Year == 9999 && d.Month == 12 && d.Day == 31 {
				break
			}
			cursor = d.AddDays(1)
		}
	}
	return result, nil
}
func ExpandEvents(events []domain.FinancialEvent, from, to domain.CalendarDate) map[string][]domain.EventOccurrence {
	result, _ := expand(context.Background(), events, domain.OperationIndex{}, from, to)
	return result
}

func compareOverrides(a, b *domain.DayCostOverride) int {
	if a.Priority != b.Priority {
		return cmp.Compare(a.Priority, b.Priority)
	}
	if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
		return order
	}
	return bytes.Compare(a.ID[:], b.ID[:])
}

func laterVersion(v, selected *domain.DayCostVersion) bool {
	return selected == nil || v.EffectiveFrom.After(selected.EffectiveFrom) ||
		(v.EffectiveFrom == selected.EffectiveFrom && v.ID > selected.ID)
}

func DayCost(date domain.CalendarDate, settings domain.UserSettings, overrides []domain.DayCostOverride) domain.Money {
	amount := settings.BaseDayCost
	var latest *domain.DayCostOverride
	for i := range overrides {
		o := &overrides[i]
		if date.Before(o.DateFrom) || date.After(o.DateTo) {
			continue
		}
		if latest == nil || compareOverrides(o, latest) > 0 {
			latest = o
		}
	}
	if latest != nil {
		amount = latest.DailyAmount
	}
	return amount
}
func dayCost(date domain.CalendarDate, input Input) domain.Money {
	settings := input.Settings
	var selected *domain.DayCostVersion
	for i := range input.DayCosts {
		v := &input.DayCosts[i]
		if !v.EffectiveFrom.After(date) && laterVersion(v, selected) {
			selected = v
		}
	}
	if selected != nil {
		settings.BaseDayCost = selected.Amount
	}
	return DayCost(date, settings, input.Overrides)
}
func resolveHorizon(ctx context.Context, input Input, index domain.OperationIndex, states map[domain.OperationKey]domain.OccurrenceStatus) (domain.CalendarDate, bool, error) {
	today := domain.DateFromTime(input.AsOf)
	limit := forecastLimit(today)
	end := domain.CalendarDate{Year: today.Year, Month: today.Month, Day: time.Date(today.Year, time.Month(today.Month)+1, 0, 0, 0, 0, 0, domain.Moscow).Day()}
	if input.Settings.HorizonPolicy == domain.HorizonCustomDate && input.Settings.HorizonCustomDate != nil {
		if input.Settings.HorizonCustomDate.After(limit) {
			return limit, true, nil
		}
		return *input.Settings.HorizonCustomDate, true, nil
	}
	if input.Settings.HorizonPolicy == domain.HorizonNextIncome {
		var nearest *domain.CalendarDate
		for _, event := range input.Events {
			if event.Kind != domain.EventKindIncome {
				continue
			}
			cursor := today
			for {
				if err := ctx.Err(); err != nil {
					return end, true, err
				}
				d, ok := domain.NextOccurrence(event.Recurrence, cursor)
				if !ok || d.After(limit) {
					break
				}
				if o, active := index.ScheduledPlan(event, d); active && states[o.OperationKey()] == "" {
					if nearest == nil || d.Before(*nearest) {
						v := d
						nearest = &v
					}
					break
				}
				if d.Year == 9999 && d.Month == 12 && d.Day == 31 {
					break
				}
				cursor = d.AddDays(1)
			}
		}
		if nearest != nil {
			return *nearest, false, nil
		}
	}
	return end, true, nil
}
func ResolveHorizon(settings domain.UserSettings, events []domain.FinancialEvent, asOf domain.CalendarDate) (domain.CalendarDate, bool) {
	d, inclusive, _ := resolveHorizon(context.Background(), Input{Settings: settings, Events: events, AsOf: asOf.Time()}, domain.OperationIndex{}, nil)
	return d, inclusive
}

type ledgerPoint struct {
	at       time.Time
	seq      int64
	amount   int64 // Free balance at an anchor, otherwise the signed change in free funds.
	anchor   *domain.BalanceAnchor
	transfer *domain.SavingsTransfer
}

func points(ctx context.Context, input Input) ([]ledgerPoint, error) {
	anchors := input.Anchors
	if len(anchors) == 0 && !input.Anchor.AnchoredAt.IsZero() {
		anchors = []domain.BalanceAnchor{input.Anchor}
	}
	result := make([]ledgerPoint, 0, len(anchors)+len(input.Occurrences)+len(input.LegacyFacts)+len(input.Transfers))
	for _, a := range anchors {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !a.AnchoredAt.After(input.AsOf) {
			result = append(result, ledgerPoint{at: a.AnchoredAt, seq: a.Sequence, amount: a.Amount.Amount, anchor: &a})
		}
	}
	for _, facts := range [][]domain.EventOccurrence{input.Occurrences, input.LegacyFacts} {
		for _, o := range facts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if o.Status != domain.OccurrenceConfirmed || o.EffectiveAt == nil || o.EffectiveAt.After(input.AsOf) {
				continue
			}
			amount := o.Amount.Amount
			if o.Kind == domain.EventKindExpense {
				amount = -amount
			}
			result = append(result, ledgerPoint{at: *o.EffectiveAt, seq: o.Sequence, amount: amount})
		}
	}
	for i := range input.Transfers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t := &input.Transfers[i]
		if t.EffectiveAt.After(input.AsOf) {
			continue
		}
		if t.FromGoalID == t.ToGoalID || t.Amount <= 0 {
			return nil, domain.Validation("transfer", "requires distinct endpoints and a positive amount")
		}
		if t.Amount > domain.MaxMoney {
			return nil, domain.CalculationOverflow()
		}
		p := ledgerPoint{at: t.EffectiveAt, seq: t.Sequence, transfer: t}
		switch {
		case t.FromGoalID == uuid.Nil:
			p.amount = -t.Amount
		case t.ToGoalID == uuid.Nil:
			p.amount = t.Amount
		}
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].at.Equal(result[j].at) {
			return result[i].seq < result[j].seq
		}
		return result[i].at.Before(result[j].at)
	})
	return result, ctx.Err()
}
func ActualBalance(ctx context.Context, input Input) (domain.Money, *domain.BalanceAnchor, error) {
	var amount int64
	var anchor *domain.BalanceAnchor
	ledger, err := points(ctx, input)
	if err != nil {
		return domain.Money{}, nil, err
	}
	for _, p := range ledger {
		if err := ctx.Err(); err != nil {
			return domain.Money{}, nil, err
		}
		if p.anchor != nil {
			amount = p.amount
			anchor = p.anchor
		} else if anchor != nil {
			var err error
			amount, err = domain.AddMoney(amount, p.amount)
			if err != nil {
				return domain.Money{}, nil, err
			}
		}
	}
	if anchor == nil {
		return domain.Money{}, nil, domain.ErrAnchorRequired
	}
	return domain.Rub(amount), anchor, nil
}

// A suffix transforms a balance by adding subsequent effects, or replacing it
// with a constant when a later control point establishes a new balance.
type transform struct {
	reset bool
	value int64
}

func (t transform) apply(value int64) (int64, error) {
	if t.reset {
		return t.value, nil
	}
	return domain.AddMoney(value, t.value)
}
func compose(day, suffix transform) (transform, error) {
	if suffix.reset {
		return suffix, nil
	}
	v, err := domain.AddMoney(day.value, suffix.value)
	return transform{day.reset, v}, err
}

type calculationDay struct {
	projection                                      domain.DayProjection
	planIncome, planRequired, planOptional, reserve int64
	ledger                                          transform
}

func moneyPtr(value int64) *domain.Money { m := domain.Rub(value); return &m }
func Calculate(input Input) Output {
	output, _ := CalculateContext(context.Background(), input)
	return output
}
func CalculateContext(ctx context.Context, input Input) (Output, error) {
	var output Output
	today := domain.DateFromTime(input.AsOf)
	if input.RangeTo.Before(input.RangeFrom) || domain.DaysBetween(input.RangeFrom, input.RangeTo) >= 366 {
		return output, domain.Validation("range", "calendar range must contain at most 366 days")
	}
	if input.RangeTo.After(forecastLimit(today)) {
		return output, domain.Validation("to", "calendar must not extend more than 3660 days from today")
	}
	if err := ctx.Err(); err != nil {
		return output, err
	}
	states := make(map[domain.OperationKey]domain.OccurrenceStatus, len(input.Occurrences))
	for _, o := range input.Occurrences {
		states[o.OperationKey()] = o.Status
	}
	index := domain.NewOperationIndex(input.Events, input.OperationExceptions, maps.Keys(states))
	horizon, inclusive, err := resolveHorizon(ctx, input, index, states)
	if err != nil {
		return output, err
	}
	last := horizon
	if !inclusive {
		last = last.AddDays(-1)
	}
	from := input.RangeFrom
	if today.Before(from) {
		from = today
	}
	to := input.RangeTo
	if today.After(to) {
		to = today
	}
	if last.After(to) {
		to = last
	}
	if err = ctx.Err(); err != nil {
		return output, err
	}
	// Materialize only the requested historical window and the bounded future.
	// Ledger points and a sparse transform bridge any invisible historical gap.
	plan, err := expand(ctx, input.Events, index, today, to)
	if err != nil {
		return output, err
	}
	historyTo := input.RangeTo
	if !historyTo.Before(today) {
		historyTo = today.AddDays(-1)
	}
	if input.RangeFrom.Before(today) {
		history, err := expand(ctx, input.Events, index, input.RangeFrom, historyTo)
		if err != nil {
			return output, err
		}
		for date, items := range history {
			plan[date] = items
		}
	}
	visible := func(date domain.CalendarDate) bool {
		return (!date.Before(today) && !date.After(to)) || (!date.Before(input.RangeFrom) && !date.After(historyTo))
	}
	for day, items := range plan {
		filtered := items[:0]
		for _, o := range items {
			key := o.OperationKey()
			if status, ok := states[key]; ok {
				if status != domain.OccurrenceCancelled {
					continue
				}
				o.Status = status
			}
			filtered = append(filtered, o)
		}
		plan[day] = filtered
	}
	for _, list := range [][]domain.EventOccurrence{input.Occurrences, input.LegacyFacts} {
		for _, saved := range list {
			var date domain.CalendarDate
			switch saved.Status {
			case domain.OccurrenceCancelled:
				if saved.SeriesDeleted {
					continue
				}
				// A cancellation with a plan appears on its scheduled day
				// above. Only a detached one can remain on the old date.
				date = saved.Date
			case domain.OccurrenceConfirmed:
				if saved.EffectiveAt == nil || saved.EffectiveAt.After(input.AsOf) {
					continue
				}
				date = domain.DateFromTime(*saved.EffectiveAt)
			default:
				continue
			}
			if !visible(date) {
				continue
			}
			o := index.ProjectSaved(saved)
			if o.Status == domain.OccurrenceCancelled && !o.PlanMissing {
				continue
			}
			plan[date.String()] = append(plan[date.String()], o)
		}
	}
	ledger, err := points(ctx, input)
	if err != nil {
		return output, err
	}
	var current int64
	var currentAnchor *domain.BalanceAnchor
	// A reconciliation within the horizon absorbs all earlier ledger
	// changes, including those at the same instant with a lower sequence.
	lastReset := -1
	for i, p := range ledger {
		if p.anchor != nil {
			if !domain.DateFromTime(p.at).After(last) {
				lastReset = i
			}
			current = p.amount
			currentAnchor = p.anchor
		} else if currentAnchor != nil {
			current, err = domain.AddMoney(current, p.amount)
			if err != nil {
				return Output{}, err
			}
		}
	}
	output.Anchor = currentAnchor
	if currentAnchor != nil {
		current, err = estimateThrough(ctx, input, current, currentAnchor, today.AddDays(-1))
		if err != nil {
			return Output{}, err
		}
	}
	var actual int64
	known := false
	var historicalAnchor *domain.BalanceAnchor
	pointIndex := 0
	apply := func(p ledgerPoint) error {
		if p.anchor != nil {
			actual = p.amount
			known = true
			historicalAnchor = p.anchor
		} else if known {
			var err error
			actual, err = domain.AddMoney(actual, p.amount)
			return err
		}
		return nil
	}
	for pointIndex < len(ledger) && ledger[pointIndex].at.Before(from.Time()) {
		if err = apply(ledger[pointIndex]); err != nil {
			return Output{}, err
		}
		pointIndex++
	}
	var projected int64 = current
	days := []calculationDay{}
	summary := domain.ForecastSummary{CurrentBalance: domain.Rub(current), HorizonDate: horizon, HorizonPolicy: input.Settings.HorizonPolicy}
	var summaryIncome int64
	dates := make([]domain.CalendarDate, 0, MaxForecastDays+367)
	for d := input.RangeFrom; !d.After(historyTo); d = d.AddDays(1) {
		dates = append(dates, d)
	}
	historyCount := len(dates)
	for d := today; !d.After(to); d = d.AddDays(1) {
		dates = append(dates, d)
	}
	// A day's net change only contributes to money for life on earlier
	// requested days. The change can exceed MaxMoney even if both balances fit.
	needsSuffix := func(d domain.CalendarDate) bool {
		return d.After(input.RangeFrom) && !d.After(last)
	}
	for _, d := range dates {
		if err = ctx.Err(); err != nil {
			return Output{}, err
		}
		day := calculationDay{projection: domain.DayProjection{Date: d, DayCost: dayCost(d, input), Events: plan[d.String()], RequiredTotal: domain.Rub(0), OptionalTotal: domain.Rub(0), IncomeTotal: domain.Rub(0)}}
		// A jump between the visible history and today must update actual state
		// without assigning all intervening effects to today's ledger transform.
		for pointIndex < len(ledger) && ledger[pointIndex].at.Before(d.Time()) {
			if err = apply(ledger[pointIndex]); err != nil {
				return Output{}, err
			}
			pointIndex++
		}
		for pointIndex < len(ledger) && ledger[pointIndex].at.Before(d.AddDays(1).Time()) {
			p := ledger[pointIndex]
			if err = apply(p); err != nil {
				return Output{}, err
			}
			if p.anchor != nil {
				day.ledger = transform{true, p.amount}
			} else if known && pointIndex > lastReset && needsSuffix(d) {
				day.ledger.value, err = domain.AddMoney(day.ledger.value, p.amount)
				if err != nil {
					return Output{}, err
				}
			}
			pointIndex++
		}
		var marked int64
		for _, o := range day.projection.Events {
			if o.Status == domain.OccurrenceCancelled {
				continue
			}
			total := &day.projection.IncomeTotal.Amount
			if o.Kind == domain.EventKindExpense {
				total = &day.projection.RequiredTotal.Amount
				if o.Necessity == domain.NecessityOptional {
					total = &day.projection.OptionalTotal.Amount
				}
			}
			*total, err = domain.AddMoney(*total, o.Amount.Amount)
			if err != nil {
				return Output{}, err
			}
			if o.Status == domain.OccurrenceConfirmed && o.CountsTowardDayBudget && o.Kind == domain.EventKindExpense {
				marked, err = domain.AddMoney(marked, o.Amount.Amount)
				if err != nil {
					return Output{}, err
				}
			}
			if o.Status != domain.OccurrencePlanned || d.Before(today) || (currentAnchor != nil && d.Before(domain.DateFromTime(currentAnchor.AnchoredAt))) {
				continue
			}
			p := &day.planIncome
			if o.Kind == domain.EventKindExpense {
				p = &day.planRequired
				if o.Necessity == domain.NecessityOptional {
					p = &day.planOptional
				}
			}
			*p, err = domain.AddMoney(*p, o.Amount.Amount)
			if err != nil {
				return Output{}, err
			}
		}
		day.reserve = day.projection.DayCost.Amount - marked
		if day.reserve < 0 {
			day.reserve = 0
		}
		if d.Before(today) {
			if known {
				estimated, err := estimateThrough(ctx, input, actual, historicalAnchor, d)
				if err != nil {
					return Output{}, err
				}
				day.projection.ExpectedBalance = moneyPtr(estimated)
			}
		} else if currentAnchor != nil {
			for _, delta := range []int64{day.planIncome, -day.planRequired, -day.planOptional, -day.reserve} {
				projected, err = domain.AddMoney(projected, delta)
				if err != nil {
					return Output{}, err
				}
			}
			day.projection.ExpectedBalance = moneyPtr(projected)
		}
		if currentAnchor != nil && !d.Before(today) && !d.After(last) {
			summary.DaysUntilHorizon++
			for _, a := range []struct {
				to     *int64
				amount int64
			}{{&summaryIncome, day.planIncome}, {&summary.RequiredRemaining.Amount, day.planRequired}, {&summary.OptionalRemaining.Amount, day.planOptional}, {&summary.DayCostRemaining.Amount, day.reserve}} {
				*a.to, err = domain.AddMoney(*a.to, a.amount)
				if err != nil {
					return Output{}, err
				}
			}
		}
		days = append(days, day)
	}
	if currentAnchor != nil {
		value := current
		for _, delta := range []int64{summaryIncome, -summary.RequiredRemaining.Amount, -summary.DayCostRemaining.Amount} {
			value, err = domain.AddMoney(value, delta)
			if err != nil {
				return Output{}, err
			}
		}
		summary.MoneyForLife = domain.Rub(value)
		summary.RequiredRemaining.Currency = "RUB"
		summary.OptionalRemaining.Currency = "RUB"
		summary.DayCostRemaining.Currency = "RUB"
		output.Summary = &summary
	}
	suffix := transform{}
	for i := len(days) - 1; i >= 0; i-- {
		if err = ctx.Err(); err != nil {
			return Output{}, err
		}
		day := &days[i]
		d := day.projection.Date
		if day.projection.ExpectedBalance == nil {
			break
		}
		if !suffix.reset && i == historyCount-1 && historyTo.Before(today.AddDays(-1)) && d.Before(last) {
			gapTo := today.AddDays(-1)
			if last.Before(gapTo) {
				gapTo = last
			}
			gap, err := historicalGap(ctx, input, ledger, historyTo.AddDays(1), gapTo)
			if err != nil {
				return Output{}, err
			}
			suffix, err = compose(gap, suffix)
			if err != nil {
				return Output{}, err
			}
		}
		if day.projection.ExpectedBalance != nil {
			value := day.projection.ExpectedBalance.Amount
			if d.Before(last) {
				value, err = suffix.apply(value)
				if err != nil {
					return Output{}, err
				}
			}
			day.projection.MoneyForLife = moneyPtr(value)
		}
		if needsSuffix(d) && !suffix.reset {
			daily := day.ledger
			for _, delta := range []int64{day.planIncome, -day.planRequired, -day.reserve} {
				daily.value, err = domain.AddMoney(daily.value, delta)
				if err != nil {
					return Output{}, err
				}
			}
			suffix, err = compose(daily, suffix)
			if err != nil {
				return Output{}, err
			}
		}
	}
	output.Revision = input.Revision
	output.Days = []domain.DayProjection{}
	for _, day := range days {
		if !day.projection.Date.Before(input.RangeFrom) && !day.projection.Date.After(input.RangeTo) {
			output.Days = append(output.Days, day.projection)
		}
	}
	return output, nil
}
