package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type handler struct{ app *service.App }
type contextKey string

const userKey contextKey = "user"

type moneyDTO struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

func (m *moneyDTO) UnmarshalJSON(data []byte) error {
	var raw struct {
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return domain.Validation("amount", "must be an integer money value")
	}
	amount, err := raw.Amount.Int64()
	if err != nil || amount > domain.MaxMoney || amount < -domain.MaxMoney {
		return domain.Validation("amount", "must be an integer within the supported money range")
	}
	if raw.Currency != "" && raw.Currency != "RUB" {
		return domain.Validation("currency", "must be RUB")
	}
	m.Amount = amount
	m.Currency = "RUB"
	return nil
}

type overrideRequest struct {
	DateFrom    string   `json:"date_from"`
	DateTo      string   `json:"date_to"`
	DailyAmount moneyDTO `json:"daily_amount"`
	Comment     string   `json:"comment"`
}

func NewRouter(app *service.App) http.Handler {
	h := &handler{app: app}
	r := chi.NewRouter()
	r.Use(recoverer, cors, requestDeadline)
	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/auth/login", h.login)
		r.Group(func(r chi.Router) {
			r.Use(noStore, h.auth)
			r.Get("/sync/identity", h.syncIdentity)
			r.Get("/analytics", h.getAnalytics)
			r.Post("/import/preview", h.previewStatement)
			r.Get("/planning", h.planning)
			r.Post("/planning", h.planning)
			r.Get("/play", h.getPlay)
			r.Post("/play", h.postPlay)
			r.Post("/calculators/cushion", calculateCushion)
			r.Post("/calculators/cushion/calendar", h.calculateCalendarCushion)
			r.Get("/savings/state", h.savingsState)
			r.Get("/savings/salary-template", h.salaryTemplate)
			r.Get("/savings/progress", h.readGoalProgress)
			r.Post("/savings/progress", h.setGoalProgress)
			r.Get("/savings/plan", h.readGoalSavingsPlan)
			r.Post("/savings/plan", h.setGoalSavingsPlan)
			r.Post("/savings/preview", h.savingsPreview)
			r.Post("/savings/create", h.savingsCommand(savings.KindCreate))
			r.Post("/savings/rename", h.savingsCommand(savings.KindRename))
			r.Post("/savings/archive", h.savingsCommand(savings.KindArchive))
			r.Post("/savings/restore", h.savingsCommand(savings.KindRestore))
			r.Post("/savings/allocate", h.savingsCommand(savings.KindAllocate))
			r.Post("/savings/return", h.savingsCommand(savings.KindReturn))
			r.Post("/savings/move", h.savingsCommand(savings.KindMove))
			r.Post("/savings/reconcile", h.savingsCommand(savings.KindReconcile))
			r.Get("/settings", h.getSettings)
			r.Put("/settings", h.putSettings)
			r.Get("/balance", h.getBalance)
			r.Post("/balance/anchor", h.postAnchor)
			r.Get("/events", clientUpdateRequired)
			r.Post("/events", clientUpdateRequired)
			r.Get("/events/{id}", clientUpdateRequired)
			r.Put("/events/{id}", clientUpdateRequired)
			r.Delete("/events/{id}", clientUpdateRequired)
			r.Put("/events/{id}/occurrences/{date}", clientUpdateRequired)
			r.Post("/operations/create", h.operation("create"))
			r.Post("/operations/edit", h.operation("edit"))
			r.Post("/operations/delete", h.operation("delete"))
			r.Post("/operations/confirm", h.operation("confirm"))
			r.Post("/operations/unconfirm", h.operation("unconfirm"))
			r.Post("/operations/cancel", h.operation("cancel"))
			r.Post("/operations/restore", h.operation("restore"))
			r.Get("/day-cost-overrides", h.listOverrides)
			r.Post("/day-cost-overrides", h.postOverride)
			r.Put("/day-cost-overrides/{id}", h.putOverride)
			r.Delete("/day-cost-overrides/{id}", h.deleteOverride)
			r.Get("/categories", h.listCategories)
			r.Get("/calendar", h.calendar)
			r.Get("/forecast", h.forecast)
			r.Get("/production-calendar", h.productionCalendarYears)
			r.Get("/production-calendar/{year}", h.productionCalendar)
		})
	})
	return r
}

func clientUpdateRequired(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusConflict, "CLIENT_UPDATE_REQUIRED", "update the client to manage individual operations", "")
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *handler) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := r.Header.Get("Authorization")
		if !strings.HasPrefix(value, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing bearer token", "")
			return
		}
		user, err := h.app.Authenticate(r.Context(), strings.TrimPrefix(value, "Bearer "))
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				respondError(w, err)
				return
			}
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid bearer token", "")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user.ID)))
	})
}

func userID(r *http.Request) uuid.UUID { return r.Context().Value(userKey).(uuid.UUID) }

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Login string `json:"login"`
	}
	if !decode(w, r, &request) {
		return
	}
	user, token, err := h.app.Login(r.Context(), request.Login)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": map[string]any{
		"id": user.ID, "login": user.Login, "created_at": user.CreatedAt.UTC(),
	}, "token": token})
}

func settingsResponse(value domain.UserSettings) map[string]any {
	var custom any
	if value.HorizonCustomDate != nil {
		custom = value.HorizonCustomDate.String()
	}
	return map[string]any{
		"base_day_cost": money(value.BaseDayCost.Amount), "horizon_policy": value.HorizonPolicy,
		"horizon_custom_date": custom, "currency": value.Currency, "updated_at": value.UpdatedAt.UTC(),
	}
}

func (h *handler) getSettings(w http.ResponseWriter, r *http.Request) {
	value, err := h.app.GetSettings(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsResponse(value))
}

func (h *handler) putSettings(w http.ResponseWriter, r *http.Request) {
	var request struct {
		BaseDayCost       moneyDTO             `json:"base_day_cost"`
		HorizonPolicy     domain.HorizonPolicy `json:"horizon_policy"`
		HorizonCustomDate *string              `json:"horizon_custom_date"`
	}
	if !decode(w, r, &request) {
		return
	}
	value := domain.UserSettings{UserID: userID(r), BaseDayCost: domain.Rub(request.BaseDayCost.Amount),
		HorizonPolicy: request.HorizonPolicy, Currency: "RUB"}
	if request.HorizonCustomDate != nil {
		date, err := domain.ParseDate(*request.HorizonCustomDate)
		if err != nil {
			respondError(w, err)
			return
		}
		value.HorizonCustomDate = &date
	}
	value, err := h.app.UpdateSettings(r.Context(), value)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsResponse(value))
}

func balanceResponse(value domain.BalanceState) map[string]any {
	return map[string]any{
		"anchor":           map[string]any{"id": value.Anchor.ID, "amount": money(value.Anchor.Amount.Amount), "anchored_at": value.Anchor.AnchoredAt.UTC()},
		"computed_balance": money(value.ComputedBalance.Amount), "as_of": value.AsOf.UTC(), "needs_balance_review": value.NeedsBalanceReview,
	}
}

func (h *handler) getBalance(w http.ResponseWriter, r *http.Request) {
	value, err := h.app.GetBalance(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, balanceResponse(value))
}

func (h *handler) postAnchor(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Amount     moneyDTO   `json:"amount"`
		AnchoredAt *time.Time `json:"anchored_at"`
	}
	if !decode(w, r, &request) {
		return
	}
	var at time.Time
	if request.AnchoredAt != nil {
		at = request.AnchoredAt.UTC()
	}
	value, err := h.app.SetAnchor(r.Context(), userID(r), request.Amount.Amount, at)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, balanceResponse(value))
}

func parsePathID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil, domain.Validation("id", "must be a UUID")
	}
	return id, nil
}

func overrideResponse(value domain.DayCostOverride) map[string]any {
	return map[string]any{"id": value.ID, "date_from": value.DateFrom.String(), "date_to": value.DateTo.String(),
		"daily_amount": money(value.DailyAmount.Amount), "comment": value.Comment, "created_at": value.CreatedAt.UTC()}
}
func mapOverride(user uuid.UUID, request overrideRequest) (domain.DayCostOverride, error) {
	from, err := domain.ParseDate(request.DateFrom)
	if err != nil {
		return domain.DayCostOverride{}, err
	}
	to, err := domain.ParseDate(request.DateTo)
	if err != nil {
		return domain.DayCostOverride{}, err
	}
	return domain.DayCostOverride{UserID: user, DateFrom: from, DateTo: to, DailyAmount: domain.Rub(request.DailyAmount.Amount), Comment: request.Comment}, nil
}
func (h *handler) postOverride(w http.ResponseWriter, r *http.Request) {
	var request overrideRequest
	if !decode(w, r, &request) {
		return
	}
	value, err := mapOverride(userID(r), request)
	if err != nil {
		respondError(w, err)
		return
	}
	value, err = h.app.CreateOverride(r.Context(), value)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, overrideResponse(value))
}
func (h *handler) listOverrides(w http.ResponseWriter, r *http.Request) {
	values, err := h.app.ListOverrides(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	items := []any{}
	for _, value := range values {
		items = append(items, overrideResponse(value))
	}
	writeJSON(w, http.StatusOK, map[string]any{"overrides": items})
}
func (h *handler) putOverride(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var request overrideRequest
	if !decode(w, r, &request) {
		return
	}
	value, err := mapOverride(userID(r), request)
	if err != nil {
		respondError(w, err)
		return
	}
	value.ID = id
	value, err = h.app.UpdateOverride(r.Context(), value)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, overrideResponse(value))
}
func (h *handler) deleteOverride(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	if err = h.app.DeleteOverride(r.Context(), userID(r), id); err != nil {
		respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) listCategories(w http.ResponseWriter, r *http.Request) {
	values, err := h.app.ListCategories(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	items := []any{}
	for _, value := range values {
		if kind := r.URL.Query().Get("kind"); kind == "" || kind == string(value.Kind) {
			items = append(items, map[string]any{"id": value.ID, "name": value.Name, "kind": value.Kind, "is_default": value.IsDefault, "system_code": value.SystemCode})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": items})
}

func occurrenceResponse(value domain.EventOccurrence) map[string]any {
	var category any
	if value.CategoryID != nil {
		category = value.CategoryID.String()
	}
	return map[string]any{"event_id": value.EventID, "kind": value.Kind, "necessity": value.Necessity,
		"amount": money(value.Amount.Amount), "category_id": category, "comment": value.Comment,
		"occurrence_date": value.Date.String(), "status": value.Status, "effective_at": value.EffectiveAt,
		"counts_toward_day_budget": value.CountsTowardDayBudget, "series_deleted": value.SeriesDeleted}
}
func summaryResponse(value domain.ForecastSummary) map[string]any {
	return map[string]any{"current_balance": money(value.CurrentBalance.Amount), "money_for_life": money(value.MoneyForLife.Amount),
		"horizon_date": value.HorizonDate.String(), "horizon_policy": value.HorizonPolicy,
		"required_remaining": money(value.RequiredRemaining.Amount), "day_cost_remaining": money(value.DayCostRemaining.Amount),
		"optional_remaining": money(value.OptionalRemaining.Amount), "days_until_horizon": value.DaysUntilHorizon}
}
func addPlanBounds(entry map[string]any, event domain.EventOccurrence) {
	if event.DateTo != nil {
		entry["date_to"] = event.DateTo.String()
	}
	if event.AmountMin != nil {
		entry["amount_min"] = money(event.AmountMin.Amount)
	}
	if event.PlannedAmount != nil {
		entry["planned_amount"] = money(event.PlannedAmount.Amount)
	}
}

func operationEntries(items []domain.EventOccurrence, version string) []any {
	events := make([]any, 0, len(items))
	for _, event := range items {
		entry := occurrenceResponse(event)
		addPlanBounds(entry, event)
		entry["operation_id"] = event.OperationKey().String()
		entry["planned_goal_id"] = nullableID(event.PlannedGoalID)
		entry["funded_goal_id"] = nullableID(event.FundingGoalID)
		entry["scheduled_date"] = event.PlanDate().String()
		entry["plan_available"] = !event.PlanMissing
		entry["version"] = version
		events = append(events, entry)
	}
	return events
}

func operationDayResponse(day domain.DayProjection, version string) map[string]any {
	return map[string]any{"date": day.Date.String(), "day_cost": money(day.DayCost.Amount), "events": operationEntries(day.Events, version)}
}

func calendarWindow(value forecast.Output, version string, days []any, summary any) map[string]any {
	result := map[string]any{"days": days, "summary": summary, "version": version}
	if len(value.OngoingRanges) != 0 {
		result["ongoing_ranges"] = operationEntries(value.OngoingRanges, version)
	}
	return result
}

func OperationDaysResponse(value forecast.Output) map[string]any {
	version := strconv.FormatInt(value.Revision, 10)
	days := make([]any, 0, len(value.Days))
	for _, day := range value.Days {
		days = append(days, operationDayResponse(day, version))
	}
	return calendarWindow(value, version, days, nil)
}

func calendarResponse(value forecast.Output) map[string]any {
	version := strconv.FormatInt(value.Revision, 10)
	days := make([]any, 0, len(value.Days))
	for _, day := range value.Days {
		entry := operationDayResponse(day, version)
		entry["expected_balance"] = nullableMoney(day.ExpectedBalance)
		entry["money_for_life"] = nullableMoney(day.MoneyForLife)
		entry["income_total"] = money(day.IncomeTotal.Amount)
		entry["required_total"] = money(day.RequiredTotal.Amount)
		entry["optional_total"] = money(day.OptionalTotal.Amount)
		days = append(days, entry)
	}
	var summary any
	if value.Summary != nil {
		summary = summaryResponse(*value.Summary)
	}
	return calendarWindow(value, version, days, summary)
}

func nullableMoney(value *domain.Money) any {
	if value == nil {
		return nil
	}
	return money(value.Amount)
}
func (h *handler) calendar(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	from, err := domain.ParseDate(query.Get("from"))
	if err != nil {
		respondError(w, err)
		return
	}
	to, err := domain.ParseDate(query.Get("to"))
	if err != nil {
		respondError(w, err)
		return
	}
	if views, present := query["view"]; present {
		if len(views) != 1 || views[0] != "operations" {
			respondError(w, domain.Validation("view", "must be operations or omitted"))
			return
		}
		value, err := h.app.OperationDays(r.Context(), userID(r), from, to)
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, OperationDaysResponse(value))
		return
	}
	value, err := h.app.Calendar(r.Context(), userID(r), from, to)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendarResponse(value))
}
func (h *handler) forecast(w http.ResponseWriter, r *http.Request) {
	value, err := h.app.Forecast(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summaryResponse(value))
}

func money(amount int64) moneyDTO { return moneyDTO{Amount: amount, Currency: "RUB"} }
func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		if errors.Is(err, domain.ErrValidation) {
			respondError(w, err)
			return false
		}
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed JSON request", "")
		return false
	}
	return true
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func respondError(w http.ResponseWriter, err error) {
	if errors.Is(err, productioncalendar.ErrYearUnavailable) {
		writeError(w, http.StatusNotFound, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE", "verified calendar is not available for this year", "")
		return
	}
	if errors.Is(err, productioncalendar.ErrUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "PRODUCTION_CALENDAR_UNAVAILABLE", "published calendar is unavailable", "")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		writeError(w, http.StatusServiceUnavailable, "CALCULATION_TIMEOUT", "request exceeded the processing deadline", "")
		return
	}
	var typed *domain.DomainError
	if errors.As(err, &typed) {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrAnchorRequired) || errors.Is(err, domain.ErrConflict) {
			status = http.StatusConflict
		} else if errors.Is(err, domain.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, typed.Code, typed.Message, typed.Field)
		return
	}
	if errors.Is(err, domain.ErrAnchorRequired) {
		writeError(w, http.StatusConflict, "ANCHOR_REQUIRED", "balance anchor is required", "")
		return
	}
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "resource not found", "")
		return
	}
	if errors.Is(err, domain.ErrConflict) {
		writeError(w, http.StatusConflict, "CONFLICT", err.Error(), "")
		return
	}
	writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error", "")
}
func requestDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func writeError(w http.ResponseWriter, status int, code, message, field string) {
	details := []any{}
	if field != "" {
		details = append(details, map[string]string{"field": field, "message": message})
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": message, "details": details}})
}
func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error", "")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
