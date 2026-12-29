package forecast

import (
	"bytes"
	"cmp"
	"context"
	"sort"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

type Input struct {
	Revision            int64
	OperationExceptions []domain.OperationException
	PlanGoalIDs         map[domain.OperationKey]uuid.UUID `json:"-"`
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

	// Set only when removing a marked fact after validating the changed
	// day's totals. Ordinary reads and new confirmations remain strict.
	ReducingMarkedDay domain.CalendarDate
}
type Output struct {
	Revision      int64
	Days          []domain.DayProjection
	Summary       *domain.ForecastSummary
	Anchor        *domain.BalanceAnchor
	OngoingRanges []domain.EventOccurrence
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

func expansionLimitError() error {
	return domain.Validation("range", "calculation contains too many occurrences")
}

// Reject only windows that cannot fit even if every exception removes one
// date. Saved statuses are applied after expansion, including cancellations.
func checkExpansionLimit(ctx context.Context, input Input, from, to domain.CalendarDate) error {
	days := domain.DaysBetween(from, to) + 1
	if days <= 0 || int64(len(input.Events)) <= maxExpandedOccurrences/days {
		return nil
	}
	count := -int64(len(input.OperationExceptions))
	for _, event := range input.Events {
		if err := ctx.Err(); err != nil {
			return err
		}
		rule := event.Recurrence
		if rule.Type != domain.RecurrenceEveryNDays {
			continue
		}
		first, ok := domain.NextOccurrence(rule, from)
		if !ok || first.After(to) {
			continue
		}
		last := to
		if rule.Until != nil && rule.Until.Before(last) {
			last = *rule.Until
		}
		// DaysBetween counts calendar steps exactly in the fixed Moscow zone.
		count += 1 + domain.DaysBetween(first, last)/int64(*rule.IntervalDays)
		if count > maxExpandedOccurrences {
			return expansionLimitError()
		}
	}
	return nil
}

func expand(ctx context.Context, input Input, index domain.OperationIndex, from, to domain.CalendarDate) (map[string][]domain.EventOccurrence, error) {
	if err := checkExpansionLimit(ctx, input, from, to); err != nil {
		return nil, err
	}
	result := map[string][]domain.EventOccurrence{}
	count := 0
	for _, event := range input.Events {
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
					return nil, expansionLimitError()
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
	result, _ := expand(context.Background(), Input{Events: events}, domain.OperationIndex{}, from, to)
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

// SavingsHorizon returns the last included date of the budget projection.
// NEXT_INCOME depends on the actual schedule and excludes the income day.
func SavingsHorizon(ctx context.Context, input Input) (domain.CalendarDate, error) {
	if err := ctx.Err(); err != nil {
		return domain.CalendarDate{}, err
	}
	index, states := indexOperations(input)
	date, inclusive, err := resolveHorizon(ctx, input, index, states)
	if !inclusive {
		date = date.AddDays(-1)
	}
	return date, err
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
	purchase *domain.EventOccurrence // Goal-funded expense, no change to free funds.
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
		for i := range facts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			o := &facts[i]
			if o.EffectiveAt != nil && o.EffectiveAt.After(input.AsOf) {
				continue
			}
			if o.FundingGoalID != uuid.Nil {
				if err := validateGoalPurchase(o); err != nil {
					return nil, err
				}
				result = append(result, ledgerPoint{at: *o.EffectiveAt, seq: o.Sequence, purchase: o})
				continue
			}
			if o.Status != domain.OccurrenceConfirmed || o.EffectiveAt == nil {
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
	if err := ValidateCalendarRange(input.RangeFrom, input.RangeTo); err != nil {
		return output, err
	}
	if input.RangeTo.After(forecastLimit(today)) {
		return output, domain.Validation("to", "calendar must not extend more than 3660 days from today")
	}
	if err := ctx.Err(); err != nil {
		return output, err
	}
	index, states := indexOperations(input)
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
	historyTo := input.RangeTo
	if !historyTo.Before(today) {
		historyTo = today.AddDays(-1)
	}
	plan, err := projectOperations(ctx, input, index, states,
		dateWindow{today, to}, dateWindow{input.RangeFrom, historyTo})
	if err != nil {
		return output, err
	}
	// The visible window and the forecast may start on different dates.
	// A range starting between them is a continuation for just one of them.
	ongoing, err := ongoingRanges(ctx, input, index, states, input.RangeFrom)
	if err != nil {
		return Output{}, err
	}
	carried := ongoing
	if input.RangeFrom != today {
		carried, err = ongoingRanges(ctx, input, index, states, today)
		if err != nil {
			return Output{}, err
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
		day := calculationDay{projection: domain.DayProjection{Date: d, DayCost: dayCost(d, input), Events: plan[d.String()]}}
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
		var totals, plans dayTotals
		for _, o := range day.projection.Events {
			totals.add(o)
			if !d.Before(today) {
				plans.addFreePlan(o)
			}
		}
		// Charge open past starts once, without posting another calendar
		// entry or changing the daily totals and remaining day budget.
		if d == today {
			for _, o := range carried {
				plans.addFreePlan(o)
			}
		}
		if err := plans.check(dayTotals{}); err != nil {
			return Output{}, err
		}
		day.planIncome, day.planRequired, day.planOptional = plans.income.amount, plans.required.amount, plans.optional.amount
		if err := totals.check(dayTotals{}); err != nil {
			return Output{}, err
		}
		day.projection.IncomeTotal = domain.Rub(totals.income.amount)
		day.projection.RequiredTotal = domain.Rub(totals.required.amount)
		day.projection.OptionalTotal = domain.Rub(totals.optional.amount)
		day.reserve = totals.marked.reserve(day.projection.DayCost)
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
	output.OngoingRanges = ongoing
	output.Revision = input.Revision
	output.Days = []domain.DayProjection{}
	for _, day := range days {
		if !day.projection.Date.Before(input.RangeFrom) && !day.projection.Date.After(input.RangeTo) {
			output.Days = append(output.Days, day.projection)
		}
	}
	return output, nil
}
