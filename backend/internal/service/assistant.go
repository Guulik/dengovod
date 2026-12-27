package service

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

const MaxAssistantSnapshotBytes = 4 << 20

type AssistantMoney struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}
type AssistantRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}
type AssistantCapabilities struct {
	Accounts       string `json:"accounts"`
	Savings        bool   `json:"savings"`
	Transfers      bool   `json:"transfers"`
	CreditAccounts bool   `json:"credit_accounts"`
	RecurringPlans bool   `json:"recurring_plans"`
	Writes         bool   `json:"writes"`
}
type AssistantBalance struct {
	Status      string          `json:"status"`
	Actual      *AssistantMoney `json:"actual"`
	Estimated   *AssistantMoney `json:"estimated"`
	AnchorAt    *time.Time      `json:"anchor_at"`
	NeedsReview bool            `json:"needs_review"`
}
type AssistantOperation struct {
	OccurrenceID          string                  `json:"occurrence_id"`
	EventID               uuid.UUID               `json:"event_id"`
	ScheduledDate         string                  `json:"scheduled_date"`
	EffectiveAt           *time.Time              `json:"effective_at"`
	Status                domain.OccurrenceStatus `json:"status"`
	Kind                  domain.EventKind        `json:"kind"`
	Amount                AssistantMoney          `json:"amount"`
	CategoryID            *uuid.UUID              `json:"category_id"`
	CategoryName          *string                 `json:"category_name"`
	CategorySystemCode    *string                 `json:"category_system_code"`
	Necessity             domain.EventNecessity   `json:"necessity"`
	Comment               string                  `json:"comment"`
	CountsTowardDayBudget bool                    `json:"counts_toward_day_budget"`
	SeriesDeleted         bool                    `json:"series_deleted"`
	Overdue               bool                    `json:"overdue"`
}
type AssistantDay struct {
	Date            string          `json:"date"`
	ExpectedBalance *AssistantMoney `json:"expected_balance"`
	DayCost         AssistantMoney  `json:"day_cost"`
	IncomeTotal     AssistantMoney  `json:"income_total"`
	RequiredTotal   AssistantMoney  `json:"required_total"`
	OptionalTotal   AssistantMoney  `json:"optional_total"`
	MoneyForLife    *AssistantMoney `json:"money_for_life"`
}
type AssistantForecast struct {
	CurrentBalance    AssistantMoney       `json:"current_balance"`
	MoneyForLife      AssistantMoney       `json:"money_for_life"`
	HorizonDate       string               `json:"horizon_date"`
	HorizonPolicy     domain.HorizonPolicy `json:"horizon_policy"`
	RequiredRemaining AssistantMoney       `json:"required_remaining"`
	DayCostRemaining  AssistantMoney       `json:"day_cost_remaining"`
	OptionalRemaining AssistantMoney       `json:"optional_remaining"`
	DaysUntilHorizon  int                  `json:"days_until_horizon"`
}
type AssistantSalary struct {
	Date         string         `json:"date"`
	Amount       AssistantMoney `json:"amount"`
	OccurrenceID string         `json:"occurrence_id"`
}
type AssistantSnapshot struct {
	Version      int                   `json:"version"`
	AsOf         time.Time             `json:"as_of"`
	Timezone     string                `json:"timezone"`
	Range        AssistantRange        `json:"range"`
	Capabilities AssistantCapabilities `json:"capabilities"`
	Balance      AssistantBalance      `json:"balance"`
	Accounts     []struct{}            `json:"accounts"`
	Operations   []AssistantOperation  `json:"operations"`
	Plans        []AssistantOperation  `json:"plans"`
	Cashflow     []AssistantDay        `json:"cashflow"`
	Forecast     *AssistantForecast    `json:"forecast"`
	NextSalary   *AssistantSalary      `json:"next_salary"`
}

func assistantMoney(m domain.Money) AssistantMoney { return AssistantMoney{m.Amount, "RUB"} }
func assistantNullableMoney(m *domain.Money) *AssistantMoney {
	if m == nil {
		return nil
	}
	v := assistantMoney(*m)
	return &v
}

func (a *App) AssistantSnapshot(ctx context.Context, owner uuid.UUID, from, to domain.CalendarDate) (AssistantSnapshot, error) {
	var empty AssistantSnapshot
	for _, date := range []domain.CalendarDate{from, to} {
		parsed, err := domain.ParseDate(date.String())
		if err != nil || parsed != date {
			return empty, domain.Validation("range", "valid calendar dates are required")
		}
	}
	if to.Before(from) || domain.DaysBetween(from, to) >= 366 {
		return empty, domain.Validation("range", "range must contain 1 to 366 days")
	}
	snapshot, err := a.store.FinancialSnapshot(ctx, owner)
	if err != nil {
		return empty, err
	}
	// The legacy read contract has no way to represent reserved funds.
	if snapshot.HasSavingsGoals || len(snapshot.Transfers) > 0 {
		return empty, errors.New("assistant snapshot unavailable for profiles with savings")
	}
	now := a.Now().UTC()
	today := domain.DateFromTime(now)
	input := forecast.Input{Anchors: snapshot.Anchors, Settings: snapshot.Settings, Events: snapshot.Events, Occurrences: snapshot.Occurrences, LegacyFacts: snapshot.LegacyFacts, Overrides: snapshot.Overrides, DayCosts: snapshot.DayCosts, RangeFrom: from, RangeTo: to, AsOf: now}
	output, err := forecast.CalculateContext(ctx, input)
	if err != nil {
		return empty, err
	}
	result := AssistantSnapshot{Version: 1, AsOf: now, Timezone: "Europe/Moscow", Range: AssistantRange{from.String(), to.String()}, Capabilities: AssistantCapabilities{Accounts: "aggregate_only", RecurringPlans: true}, Balance: AssistantBalance{Status: "ANCHOR_REQUIRED", NeedsReview: snapshot.NeedsBalanceReview}, Accounts: []struct{}{}, Operations: []AssistantOperation{}, Plans: []AssistantOperation{}, Cashflow: []AssistantDay{}}
	actual, anchor, err := forecast.ActualBalance(ctx, input)
	if err != nil && !errors.Is(err, domain.ErrAnchorRequired) {
		return empty, err
	}
	if err == nil {
		estimated, _, err := forecast.EstimatedBalance(ctx, input)
		if err != nil {
			return empty, err
		}
		at := anchor.AnchoredAt.UTC()
		result.Balance = AssistantBalance{Status: "AVAILABLE", Actual: assistantNullableMoney(&actual), Estimated: assistantNullableMoney(&estimated), AnchorAt: &at, NeedsReview: snapshot.NeedsBalanceReview}
	}
	if s := output.Summary; s != nil {
		result.Forecast = &AssistantForecast{assistantMoney(s.CurrentBalance), assistantMoney(s.MoneyForLife), s.HorizonDate.String(), s.HorizonPolicy, assistantMoney(s.RequiredRemaining), assistantMoney(s.DayCostRemaining), assistantMoney(s.OptionalRemaining), s.DaysUntilHorizon}
	}
	categories := map[uuid.UUID]domain.Category{}
	for _, category := range snapshot.Categories {
		categories[category.ID] = category
	}
	remaining := assistantJSONBudget(MaxAssistantSnapshotBytes)
	for _, day := range output.Days {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		result.Cashflow = append(result.Cashflow, AssistantDay{day.Date.String(), assistantNullableMoney(day.ExpectedBalance), assistantMoney(day.DayCost), assistantMoney(day.IncomeTotal), assistantMoney(day.RequiredTotal), assistantMoney(day.OptionalTotal), assistantNullableMoney(day.MoneyForLife)})
		for _, o := range day.Events {
			entry := AssistantOperation{OccurrenceID: o.EventID.String() + ":" + o.Date.String(), EventID: o.EventID, ScheduledDate: o.Date.String(), Status: o.Status, Kind: o.Kind, Amount: assistantMoney(o.Amount), CategoryID: o.CategoryID, Necessity: o.Necessity, Comment: o.Comment, CountsTowardDayBudget: o.CountsTowardDayBudget, SeriesDeleted: o.SeriesDeleted, Overdue: o.Status == domain.OccurrencePlanned && o.Date.Before(today)}
			if o.EffectiveAt != nil {
				at := o.EffectiveAt.UTC()
				entry.EffectiveAt = &at
			}
			if o.CategoryID != nil {
				if category, ok := categories[*o.CategoryID]; ok {
					entry.CategoryName = &category.Name
					entry.CategorySystemCode = category.SystemCode
				}
			}
			if o.LegacyFact {
				entry.OccurrenceID = "legacy:" + o.EventID.String()
			}
			if err := remaining.reserveOperation(ctx, entry); err != nil {
				return empty, err
			}
			if o.Status == domain.OccurrenceConfirmed {
				result.Operations = append(result.Operations, entry)
			} else {
				result.Plans = append(result.Plans, entry)
			}
		}
	}
	sort.Slice(result.Operations, func(i, j int) bool {
		a, b := result.Operations[i], result.Operations[j]
		if !a.EffectiveAt.Equal(*b.EffectiveAt) {
			return a.EffectiveAt.Before(*b.EffectiveAt)
		}
		return a.OccurrenceID < b.OccurrenceID
	})
	sort.Slice(result.Plans, func(i, j int) bool {
		a, b := result.Plans[i], result.Plans[j]
		if a.ScheduledDate != b.ScheduledDate {
			return a.ScheduledDate < b.ScheduledDate
		}
		return a.OccurrenceID < b.OccurrenceID
	})
	todayDate := today.String()
	for _, p := range result.Plans {
		if p.Status == domain.OccurrencePlanned && p.Kind == domain.EventKindIncome && p.ScheduledDate > todayDate && p.CategorySystemCode != nil && *p.CategorySystemCode == domain.CategorySystemSalary {
			result.NextSalary = &AssistantSalary{p.ScheduledDate, p.Amount, p.OccurrenceID}
			break
		}
	}
	// The envelope includes the array brackets. Only the separators between
	// the individually sized entries need to be added.
	commas := max(len(result.Plans)-1, 0) + max(len(result.Operations)-1, 0)
	envelope := result
	envelope.Plans = []AssistantOperation{}
	envelope.Operations = []AssistantOperation{}
	metadata, err := json.Marshal(envelope)
	if err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if len(metadata)+commas > int(remaining) {
		return empty, assistantSnapshotTooLarge()
	}
	return result, nil
}

// AssistantSnapshotJSON returns the exact bytes checked against the response limit.
func (a *App) AssistantSnapshotJSON(ctx context.Context, owner uuid.UUID, from, to domain.CalendarDate) ([]byte, error) {
	result, err := a.AssistantSnapshot(ctx, owner, from, to)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) > MaxAssistantSnapshotBytes {
		return nil, assistantSnapshotTooLarge()
	}
	return body, nil
}

func assistantSnapshotTooLarge() error {
	return domain.Validation("range", "snapshot response is too large; reduce the range")
}

// Bound the growing arrays before encoding the whole snapshot. json.Encoder
// buffers a complete value before writing, so limiting its writer is too late.
type assistantJSONBudget int

func (b *assistantJSONBudget) reserveOperation(ctx context.Context, op AssistantOperation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Account for free text separately so even one large field cannot create
	// an unbounded JSON buffer. Only the copy used for sizing is modified.
	if err := b.reserveText(ctx, op.Comment); err != nil {
		return err
	}
	op.Comment = ""
	if op.CategoryName != nil {
		if err := b.reserveText(ctx, *op.CategoryName); err != nil {
			return err
		}
		op.CategoryName = new(string)
	}
	encoded, err := json.Marshal(op)
	if err != nil {
		return err
	}
	*b -= assistantJSONBudget(len(encoded))
	if *b < 0 {
		return assistantSnapshotTooLarge()
	}
	return nil
}

func (b *assistantJSONBudget) reserveText(ctx context.Context, value string) error {
	for len(value) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(value) > int(*b) {
			return assistantSnapshotTooLarge()
		}
		// Split on rune boundaries so escaping, including invalid UTF-8,
		// has the same cost as a single encoding/json call.
		const chunk = 32 << 10
		n := len(value)
		if n > chunk {
			for i := range value {
				if i >= chunk {
					n = i
					break
				}
			}
		}
		encoded, err := json.Marshal(value[:n])
		if err != nil {
			return err
		}
		*b -= assistantJSONBudget(len(encoded) - 2) // op already includes the quotes
		if *b < 0 {
			return assistantSnapshotTooLarge()
		}
		value = value[n:]
	}
	return nil
}
