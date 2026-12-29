package forecast

import (
	"context"
	"math/big"
	"strings"
	"time"
	"unicode"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

const cushionWindow = 366

type CalendarCushionRequest struct {
	GoalID         uuid.UUID
	ReserveKopecks int64
	TargetDays     int
	Scenario       *CushionScenario
}

type CushionScenario struct {
	ReserveKopecks *int64
	Purchase       *CushionPurchase
}

type CushionPurchase struct {
	Date          domain.CalendarDate
	AmountKopecks int64
}

type CalendarCushionResult struct {
	ReserveKopecks *int64         `json:"reserve_kopecks,string,omitempty"`
	Today          string         `json:"today"`
	Through        string         `json:"through"`
	TargetDays     int            `json:"target_days"`
	Base           CushionRunway  `json:"base"`
	Scenario       *CushionRunway `json:"scenario"`
}

type CushionRunway struct {
	FullDays               int              `json:"full_days"`
	LowerBound             bool             `json:"lower_bound"`
	NoExpenses             bool             `json:"no_expenses"`
	ShortfallDate          *string          `json:"shortfall_date"`
	DeficitKopecks         *string          `json:"deficit_kopecks"`
	DailyKopecks           string           `json:"daily_kopecks"`
	RequiredKopecks        string           `json:"required_kopecks"`
	PurchaseKopecks        string           `json:"purchase_kopecks"`
	Payments               []CushionPayment `json:"payments"`
	CurrentMilestone       *int64           `json:"current_milestone"`
	NextMilestone          *int64           `json:"next_milestone"`
	RemainingKopecks       *string          `json:"remaining_kopecks"`
	TargetKopecks          string           `json:"target_kopecks"`
	TargetRemainingKopecks string           `json:"target_remaining_kopecks"`
}

type CushionPayment struct {
	Name          string `json:"name"`
	AmountKopecks int64  `json:"amount_kopecks,string"`
}

func (q CalendarCushionRequest) validate(today, through domain.CalendarDate) error {
	if today.Year < 1 || through.Year > 9999 {
		return domain.Validation("range", "calendar window is outside the supported range")
	}
	if q.GoalID != uuid.Nil && q.ReserveKopecks != 0 {
		return domain.Validation("goal_id", "provide only one reserve source")
	}
	if q.ReserveKopecks < 0 || q.ReserveKopecks > domain.MaxMoney {
		return domain.Validation("reserve_kopecks", "must be a non-negative amount within the supported range")
	}
	if q.TargetDays < 1 || q.TargetDays > cushionWindow {
		return domain.Validation("target_days", "must be between 1 and 366")
	}
	s := q.Scenario
	if s == nil {
		return nil
	}
	if s.ReserveKopecks == nil && s.Purchase == nil {
		return domain.Validation("scenario", "provide a reserve or a purchase")
	}
	if r := s.ReserveKopecks; r != nil && (*r < 0 || *r > domain.MaxMoney) {
		return domain.Validation("scenario.reserve_kopecks", "must be a non-negative amount within the supported range")
	}
	if p := s.Purchase; p != nil {
		if p.AmountKopecks <= 0 || p.AmountKopecks > domain.MaxMoney {
			return domain.Validation("amount_kopecks", "must be a positive amount within the supported range")
		}
		if p.Date.Before(today) || p.Date.After(through) {
			return domain.Validation("date", "purchase date must be inside the calendar window")
		}
	}
	return nil
}

var errNegativeCushion = &domain.DomainError{
	Code: "NEGATIVE_GOAL_BALANCE", Message: "the selected goal has a negative balance", Err: domain.ErrConflict,
}

// GoalRunway uses a goal already checked by the challenge's transaction.
// A negative balance covers no days, even when the first day is free.
func GoalRunway(ctx context.Context, snapshot domain.FinancialSnapshot, now time.Time, goalID uuid.UUID) (int, error) {
	if goalID == uuid.Nil {
		return 0, domain.Validation("goal_id", "a goal is required")
	}
	result, err := CalculateCalendarCushion(ctx, snapshot, now, CalendarCushionRequest{GoalID: goalID, TargetDays: cushionWindow})
	if err == errNegativeCushion {
		return 0, nil
	}
	return result.Base.FullDays, err
}

// CalculateCalendarCushion uses the operations view so neither an anchor nor a
// forecast horizon is needed. Both scenarios see the same effective calendar.
func CalculateCalendarCushion(ctx context.Context, snapshot domain.FinancialSnapshot, now time.Time, q CalendarCushionRequest) (CalendarCushionResult, error) {
	input := FromSnapshot(snapshot, now)
	input.RangeFrom = domain.DateFromTime(now)
	input.RangeTo = input.RangeFrom.AddDays(cushionWindow - 1)
	if err := q.validate(input.RangeFrom, input.RangeTo); err != nil {
		return CalendarCushionResult{}, err
	}
	if q.GoalID != uuid.Nil {
		balances, err := SavingsBalances(ctx, input)
		if err != nil {
			return CalendarCushionResult{}, err
		}
		q.ReserveKopecks = balances[q.GoalID]
		if q.ReserveKopecks < 0 {
			return CalendarCushionResult{}, errNegativeCushion
		}
	}
	calendar, err := OperationDays(ctx, input)
	if err != nil {
		return CalendarCushionResult{}, err
	}
	costs, err := cushionCosts(ctx, calendar, q.GoalID)
	if err != nil {
		return CalendarCushionResult{}, err
	}
	names := make(map[uuid.UUID]string, len(snapshot.Categories))
	for _, category := range snapshot.Categories {
		names[category.ID] = strings.TrimSpace(category.Name)
	}
	result := CalendarCushionResult{
		Today: input.RangeFrom.String(), Through: input.RangeTo.String(), TargetDays: q.TargetDays,
		Base: cushionRunway(costs, names, q.TargetDays, q.ReserveKopecks, nil),
	}
	if q.GoalID != uuid.Nil {
		result.ReserveKopecks = new(q.ReserveKopecks)
	}
	if s := q.Scenario; s != nil {
		reserve := q.ReserveKopecks
		if s.ReserveKopecks != nil {
			reserve = *s.ReserveKopecks
		}
		result.Scenario = new(cushionRunway(costs, names, q.TargetDays, reserve, s.Purchase))
	}
	if err := ctx.Err(); err != nil {
		return CalendarCushionResult{}, err
	}
	return result, nil
}

// Prefix sums include the entire requested day. A legacy calendar can
// contain enough valid payments for their sum to exceed even int64.
type cushionCost struct {
	date            domain.CalendarDate
	payments        []*domain.EventOccurrence
	daily, required big.Int
}

func cushionCosts(ctx context.Context, calendar Output, goalID uuid.UUID) ([]cushionCost, error) {
	days := calendar.Days
	costs := make([]cushionCost, len(days))
	for i := range days {
		c := &costs[i]
		day := &days[i]
		c.date = day.Date
		if i > 0 {
			c.daily.Set(&costs[i-1].daily)
			c.required.Set(&costs[i-1].required)
		}
		cost := day.DayCost
		if cost.Currency != "RUB" || cost.Amount < 0 || cost.Amount > domain.MaxMoney {
			return nil, domain.CalculationOverflow()
		}
		if i == 0 {
			// The cushion window starts today. Earlier open expenses are
			// due once today and remain in all subsequent prefix sums.
			for j := range calendar.OngoingRanges {
				if err := c.addEvent(ctx, &calendar.OngoingRanges[j], goalID); err != nil {
					return nil, err
				}
			}
		}
		var totals dayTotals
		for j := range day.Events {
			if err := c.addEvent(ctx, &day.Events[j], goalID); err != nil {
				return nil, err
			}
			totals.add(day.Events[j])
		}
		c.daily.Add(&c.daily, big.NewInt(totals.marked.reserve(cost)))
	}
	return costs, nil
}

func (c *cushionCost) addEvent(ctx context.Context, o *domain.EventOccurrence, goalID uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.Amount.Currency != "RUB" || o.Amount.Amount <= 0 || o.Amount.Amount > domain.MaxMoney {
		return domain.CalculationOverflow()
	}
	if cushionPayment(*o, goalID) {
		c.payments = append(c.payments, o)
		c.required.Add(&c.required, big.NewInt(o.Amount.Amount))
	}
	return nil
}

func cushionPayment(o domain.EventOccurrence, goalID uuid.UUID) bool {
	return o.Status == domain.OccurrencePlanned && o.Kind == domain.EventKindExpense && o.Necessity == domain.NecessityRequired &&
		(o.PlannedGoalID == uuid.Nil || o.PlannedGoalID == goalID)
}

func (c *cushionCost) purchase(p *CushionPurchase) *big.Int {
	if p != nil && !c.date.Before(p.Date) {
		return big.NewInt(p.AmountKopecks)
	}
	return new(big.Int)
}

func (c *cushionCost) total(p *CushionPurchase) *big.Int {
	total := new(big.Int).Add(&c.daily, &c.required)
	return total.Add(total, c.purchase(p))
}

func cushionRunway(costs []cushionCost, names map[uuid.UUID]string, target int, reserve int64, purchase *CushionPurchase) CushionRunway {
	funds := big.NewInt(reserve)
	out := CushionRunway{Payments: []CushionPayment{}}
	var last *cushionCost
	for i := range costs {
		last = &costs[i]
		total := last.total(purchase)
		if total.Cmp(funds) > 0 {
			out.ShortfallDate = new(last.date.String())
			out.DeficitKopecks = new(total.Sub(total, funds).String())
			for _, o := range last.payments {
				out.Payments = append(out.Payments, CushionPayment{paymentName(*o, names), o.Amount.Amount})
			}
			break
		}
		out.FullDays++
	}
	out.LowerBound = out.FullDays == len(costs)
	out.NoExpenses = out.LowerBound && last.total(purchase).Sign() == 0
	out.DailyKopecks = last.daily.String()
	out.RequiredKopecks = last.required.String()
	out.PurchaseKopecks = last.purchase(purchase).String()

	// A purchase after the first shortfall still affects later targets.
	needed := costs[target-1].total(purchase)
	out.TargetKopecks = needed.String()
	out.TargetRemainingKopecks = "0"
	if needed.Cmp(funds) > 0 {
		out.TargetRemainingKopecks = needed.Sub(needed, funds).String()
	}
	for _, days := range domain.CushionMilestones() {
		if days <= int64(out.FullDays) {
			out.CurrentMilestone = &days
			continue
		}
		out.NextMilestone = &days
		amount := costs[days-1].total(purchase)
		out.RemainingKopecks = new(amount.Sub(amount, funds).String())
		break
	}
	return out
}

func paymentName(o domain.EventOccurrence, categories map[uuid.UUID]string) string {
	trim := func(s string) string {
		return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0xfeff })
	}
	if name := trim(o.Comment); name != "" {
		return name
	}
	if o.CategoryID != nil && trim(categories[*o.CategoryID]) != "" {
		return trim(categories[*o.CategoryID])
	}
	return "Обязательный расход"
}
