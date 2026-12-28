package service

import (
	"context"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

type App struct {
	rules     *rules.Source
	store     repository.Store
	Now       func() time.Time
	calendars productioncalendar.Provider
}

type Option func(*App)

func WithRules(source *rules.Source) Option {
	return func(app *App) { app.rules = source }
}

func WithProductionCalendar(provider productioncalendar.Provider) Option {
	return func(app *App) { app.calendars = provider }
}
func New(store repository.Store, options ...Option) *App {
	app := &App{store: store, Now: func() time.Time { return time.Now().UTC() }, calendars: productioncalendar.Embedded()}
	for _, option := range options {
		option(app)
	}
	return app
}
func (a *App) ProductionCalendarYears(ctx context.Context) ([]int, error) {
	return a.calendars.Years(ctx)
}
func (a *App) ProductionCalendar(ctx context.Context, year int) (productioncalendar.Calendar, error) {
	return a.calendars.Year(ctx, year)
}

func (a *App) Login(ctx context.Context, login string) (domain.User, string, error) {
	user, err := a.store.ProvisionUser(ctx, login)
	if err != nil {
		return user, "", err
	}
	return user, user.ID.String(), nil
}

func (a *App) Authenticate(ctx context.Context, token string) (domain.User, error) {
	id, err := uuid.Parse(strings.TrimSpace(token))
	if err != nil {
		return domain.User{}, domain.ErrNotFound
	}
	return a.store.UserByID(ctx, id)
}

func (a *App) GetSettings(ctx context.Context, userID uuid.UUID) (domain.UserSettings, error) {
	return a.store.GetSettings(ctx, userID)
}

func (a *App) UpdateSettings(ctx context.Context, settings domain.UserSettings) (domain.UserSettings, error) {
	if settings.Currency == "" {
		settings.Currency = "RUB"
	}
	settings.BaseDayCost.Currency = settings.Currency
	if err := domain.ValidateSettings(settings); err != nil {
		return settings, err
	}
	today := domain.DateFromTime(a.Now())
	if settings.HorizonPolicy == domain.HorizonCustomDate && settings.HorizonCustomDate != nil &&
		(settings.HorizonCustomDate.Before(today) || domain.DaysBetween(today, *settings.HorizonCustomDate) > 3660) {
		return settings, domain.Validation("horizon_custom_date", "must be between today and 3660 days from today")
	}
	settings.UpdatedAt = a.Now().UTC()
	if err := a.store.UpdateSettings(ctx, settings); err != nil {
		return settings, err
	}
	return a.store.GetSettings(ctx, settings.UserID)
}

func (a *App) SetAnchor(ctx context.Context, userID uuid.UUID, amount int64, anchoredAt time.Time) (domain.BalanceState, error) {
	if amount < 0 || amount > domain.MaxMoney {
		return domain.BalanceState{}, domain.Validation("amount", "must be between 0 and 9007199254740991")
	}
	if anchoredAt.IsZero() {
		anchoredAt = a.Now()
	}
	if anchoredAt.After(a.Now()) || anchoredAt.Year() < 1 || anchoredAt.Year() > 9999 {
		return domain.BalanceState{}, domain.Validation("anchored_at", "must be a non-future timestamp from year 0001")
	}
	anchor := domain.BalanceAnchor{
		ID: uuid.New(), UserID: userID, Amount: domain.Rub(amount),
		AnchoredAt: anchoredAt.UTC(), CreatedAt: a.Now().UTC(),
	}
	if err := a.store.CreateAnchor(ctx, anchor); err != nil {
		return domain.BalanceState{}, err
	}
	return a.GetBalance(ctx, userID)
}

func (a *App) GetBalance(ctx context.Context, userID uuid.UUID) (domain.BalanceState, error) {
	snapshot, err := a.store.FinancialSnapshot(ctx, userID)
	if err != nil {
		return domain.BalanceState{}, err
	}
	now := a.Now().UTC()
	amount, anchor, err := forecast.EstimatedBalance(ctx, forecast.FromSnapshot(snapshot, now))
	if err != nil {
		return domain.BalanceState{}, err
	}
	return domain.BalanceState{Anchor: *anchor, ComputedBalance: amount, AsOf: now, NeedsBalanceReview: snapshot.NeedsBalanceReview}, nil
}

func (a *App) CreateEvent(ctx context.Context, event domain.FinancialEvent) (domain.FinancialEvent, error) {
	if event.ID == uuid.Nil {
		event.ID = uuid.New()
	}
	if event.Necessity == "" {
		event.Necessity = domain.NecessityRequired
	}
	event.Amount.Currency = "RUB"
	if err := domain.ValidateEvent(event); err != nil {
		return event, err
	}
	now := a.Now().UTC()
	event.CreatedAt, event.UpdatedAt = now, now
	if err := a.store.CreateEvent(ctx, event); err != nil {
		return event, err
	}
	return event, nil
}

func (a *App) UpdateEvent(ctx context.Context, event domain.FinancialEvent) (domain.FinancialEvent, error) {
	existing, err := a.store.GetEvent(ctx, event.UserID, event.ID)
	if err != nil {
		return event, err
	}
	event.CreatedAt = existing.CreatedAt
	event.UpdatedAt = a.Now().UTC()
	event.Amount.Currency = "RUB"
	if err = domain.ValidateEvent(event); err != nil {
		return event, err
	}
	if err = a.store.UpdateEvent(ctx, event); err != nil {
		return event, err
	}
	return a.store.GetEvent(ctx, event.UserID, event.ID)
}

func (a *App) DeleteEvent(ctx context.Context, userID, id uuid.UUID) error {
	return a.store.DeleteEvent(ctx, userID, id)
}
func (a *App) GetEvent(ctx context.Context, userID, id uuid.UUID) (domain.FinancialEvent, error) {
	return a.store.GetEvent(ctx, userID, id)
}
func (a *App) ListEvents(ctx context.Context, userID uuid.UUID) ([]domain.FinancialEvent, error) {
	return a.store.ListEvents(ctx, userID)
}

func (a *App) CreateOverride(ctx context.Context, value domain.DayCostOverride) (domain.DayCostOverride, error) {
	if value.ID == uuid.Nil {
		value.ID = uuid.New()
	}
	value.DailyAmount.Currency = "RUB"
	if err := domain.ValidateOverride(value); err != nil {
		return value, err
	}
	value.CreatedAt = a.Now().UTC()
	if err := a.store.CreateOverride(ctx, value); err != nil {
		return value, err
	}
	return value, nil
}
func (a *App) UpdateOverride(ctx context.Context, value domain.DayCostOverride) (domain.DayCostOverride, error) {
	existing, err := a.store.GetOverride(ctx, value.UserID, value.ID)
	if err != nil {
		return value, err
	}
	value.CreatedAt = existing.CreatedAt
	value.DailyAmount.Currency = "RUB"
	if err = domain.ValidateOverride(value); err != nil {
		return value, err
	}
	if err = a.store.UpdateOverride(ctx, value); err != nil {
		return value, err
	}
	return a.store.GetOverride(ctx, value.UserID, value.ID)
}
func (a *App) DeleteOverride(ctx context.Context, userID, id uuid.UUID) error {
	return a.store.DeleteOverride(ctx, userID, id)
}
func (a *App) ListOverrides(ctx context.Context, userID uuid.UUID) ([]domain.DayCostOverride, error) {
	return a.store.ListOverrides(ctx, userID)
}
func (a *App) ListCategories(ctx context.Context, userID uuid.UUID) ([]domain.Category, error) {
	return a.store.ListCategories(ctx, userID)
}

func (a *App) Calendar(ctx context.Context, userID uuid.UUID, from, to domain.CalendarDate) (forecast.Output, error) {
	if err := forecast.ValidateCalendarRange(from, to); err != nil {
		return forecast.Output{}, err
	}
	if domain.DaysBetween(domain.DateFromTime(a.Now()), to) > forecast.MaxForecastDays {
		return forecast.Output{}, domain.Validation("to", "calendar must not extend more than 3660 days from today")
	}
	return a.calculate(ctx, userID, from, to)
}

// OperationDays reads the selected window directly. No forecast is needed to
// identify and fix a plan beyond the horizon or a day with overflowing totals.
func (a *App) OperationDays(ctx context.Context, userID uuid.UUID, from, to domain.CalendarDate) (forecast.Output, error) {
	if err := forecast.ValidateCalendarRange(from, to); err != nil {
		return forecast.Output{}, err
	}
	input, err := a.calendarInput(ctx, userID, from, to)
	if err != nil {
		return forecast.Output{}, err
	}
	return forecast.OperationDays(ctx, input)
}

func (a *App) Forecast(ctx context.Context, userID uuid.UUID) (domain.ForecastSummary, error) {
	today := domain.DateFromTime(a.Now())
	output, err := a.calculate(ctx, userID, today, today)
	if err != nil {
		return domain.ForecastSummary{}, err
	}
	if output.Summary == nil {
		return domain.ForecastSummary{}, domain.ErrAnchorRequired
	}
	return *output.Summary, nil
}

func (a *App) calendarInput(ctx context.Context, userID uuid.UUID, from, to domain.CalendarDate) (forecast.Input, error) {
	snapshot, err := a.store.FinancialSnapshot(ctx, userID)
	if err != nil {
		return forecast.Input{}, err
	}
	input := forecast.FromSnapshot(snapshot, a.Now())
	input.RangeFrom, input.RangeTo = from, to
	return input, nil
}

func (a *App) calculate(ctx context.Context, userID uuid.UUID, from, to domain.CalendarDate) (forecast.Output, error) {
	input, err := a.calendarInput(ctx, userID, from, to)
	if err != nil {
		return forecast.Output{}, err
	}
	return forecast.CalculateContext(ctx, input)
}

func (a *App) ChangeOccurrence(ctx context.Context, userID, eventID uuid.UUID, date domain.CalendarDate, change domain.OccurrenceChange) (domain.OccurrenceResult, error) {
	if change.Status != domain.OccurrenceConfirmed && change.Status != domain.OccurrencePlanned && change.Status != domain.OccurrenceCancelled {
		return domain.OccurrenceResult{}, domain.Validation("status", "is invalid")
	}
	if change.Status != domain.OccurrenceConfirmed && (change.EffectiveAt != nil || change.CountsTowardDayBudget != nil) {
		return domain.OccurrenceResult{}, domain.Validation("status", "execution fields are only allowed for CONFIRMED")
	}
	change.Now = a.Now().UTC()
	return a.store.ChangeOccurrence(ctx, userID, eventID, date, change)
}
