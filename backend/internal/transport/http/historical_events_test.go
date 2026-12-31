package httptransport

import (
	"errors"
	"net/http"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// NewHistoricalRouter is only for pre-transition regression tests. All legacy
// event handlers live exclusively in this file. Other requests use NewRouter.
func NewHistoricalRouter(app *service.App) http.Handler {
	h := &handler{app: app}
	root := chi.NewRouter()
	root.Group(func(legacy chi.Router) {
		legacy.Use(recoverer, cors, requestDeadline, h.auth)
		legacy.Get("/api/v1/events", h.listEvents)
		legacy.Get("/api/v1/events/{id}", h.getEvent)
		legacy.Post("/api/v1/events", h.postEvent)
		legacy.Put("/api/v1/events/{id}", h.putEvent)
		legacy.Delete("/api/v1/events/{id}", h.deleteEvent)
		legacy.Put("/api/v1/events/{id}/occurrences/{date}", h.putOccurrence)
	})
	root.Mount("/", NewRouter(app))
	return root
}

type recurrenceDTO struct {
	Type         domain.RecurrenceType `json:"type"`
	StartDate    string                `json:"start_date"`
	DayOfMonth   *int                  `json:"day_of_month"`
	IntervalDays *int                  `json:"interval_days"`
	UntilDate    *string               `json:"until_date"`
}
type eventRequest struct {
	Kind       *domain.EventKind      `json:"kind"`
	Necessity  *domain.EventNecessity `json:"necessity"`
	Amount     *moneyDTO              `json:"amount"`
	CategoryID *string                `json:"category_id"`
	Comment    *string                `json:"comment"`
	Recurrence *recurrenceDTO         `json:"recurrence"`
}

func parseRecurrence(value recurrenceDTO) (domain.RecurrenceRule, error) {
	start, err := domain.ParseDate(value.StartDate)
	if err != nil {
		return domain.RecurrenceRule{}, err
	}
	result := domain.RecurrenceRule{Type: value.Type, StartDate: start, DayOfMonth: value.DayOfMonth, IntervalDays: value.IntervalDays}
	if value.UntilDate != nil {
		until, parseErr := domain.ParseDate(*value.UntilDate)
		if parseErr != nil {
			return result, parseErr
		}
		result.Until = &until
	}
	return result, nil
}

func applyEventRequest(value *domain.FinancialEvent, request eventRequest) error {
	if request.Kind != nil {
		value.Kind = *request.Kind
	}
	if request.Necessity != nil {
		value.Necessity = *request.Necessity
	}
	if request.Amount != nil {
		value.Amount = domain.Rub(request.Amount.Amount)
	}
	if request.CategoryID != nil {
		if *request.CategoryID == "" {
			value.CategoryID = nil
		} else {
			id, err := uuid.Parse(*request.CategoryID)
			if err != nil {
				return domain.Validation("category_id", "must be a UUID")
			}
			value.CategoryID = &id
		}
	}
	if request.Comment != nil {
		value.Comment = *request.Comment
	}
	if request.Recurrence != nil {
		recurrence, err := parseRecurrence(*request.Recurrence)
		if err != nil {
			return err
		}
		value.Recurrence = recurrence
	}
	return nil
}

func (h *handler) postEvent(w http.ResponseWriter, r *http.Request) {
	var request eventRequest
	if !decode(w, r, &request) {
		return
	}
	value := domain.FinancialEvent{UserID: userID(r)}
	if err := applyEventRequest(&value, request); err != nil {
		respondError(w, err)
		return
	}
	value, err := h.app.CreateEvent(r.Context(), value)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, eventResponse(value))
}

func (h *handler) putEvent(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	value, err := h.app.GetEvent(r.Context(), userID(r), id)
	if err != nil {
		respondError(w, err)
		return
	}
	var request eventRequest
	if !decode(w, r, &request) {
		return
	}
	if err = applyEventRequest(&value, request); err != nil {
		respondError(w, err)
		return
	}
	value, err = h.app.UpdateEvent(r.Context(), value)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, eventResponse(value))
}
func (h *handler) deleteEvent(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	if err = h.app.DeleteEvent(r.Context(), userID(r), id); err != nil {
		respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) putOccurrence(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	date, err := domain.ParseDate(chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), "occurrence_date")
		return
	}
	var request struct {
		Status                domain.OccurrenceStatus `json:"status"`
		EffectiveAt           *time.Time              `json:"effective_at"`
		CountsTowardDayBudget *bool                   `json:"counts_toward_day_budget"`
	}
	if !decode(w, r, &request) {
		return
	}
	value, err := h.app.ChangeOccurrence(r.Context(), userID(r), id, date, domain.OccurrenceChange{Status: request.Status, EffectiveAt: request.EffectiveAt, CountsTowardDayBudget: request.CountsTowardDayBudget})
	if err != nil {
		if errors.Is(err, domain.ErrValidation) {
			writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), "")
		} else {
			respondError(w, err)
		}
		return
	}
	response := occurrenceResponse(value.EventOccurrence)
	response["plan_restored"] = value.PlanRestored
	writeJSON(w, http.StatusOK, response)
}

func eventResponse(value domain.FinancialEvent) map[string]any {
	var category any
	if value.CategoryID != nil {
		category = value.CategoryID.String()
	}
	var until any
	if value.Recurrence.Until != nil {
		until = value.Recurrence.Until.String()
	}
	return map[string]any{
		"id": value.ID, "kind": value.Kind, "necessity": value.Necessity, "amount": money(value.Amount.Amount),
		"category_id": category, "comment": value.Comment,
		"recurrence": map[string]any{"type": value.Recurrence.Type, "start_date": value.Recurrence.StartDate.String(),
			"day_of_month": value.Recurrence.DayOfMonth, "interval_days": value.Recurrence.IntervalDays, "until_date": until},
		"created_at": value.CreatedAt.UTC(), "updated_at": value.UpdatedAt.UTC(),
	}
}

func (h *handler) getEvent(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	value, err := h.app.GetEvent(r.Context(), userID(r), id)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, eventResponse(value))
}
func (h *handler) listEvents(w http.ResponseWriter, r *http.Request) {
	values, err := h.app.ListEvents(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	items := []any{}
	for _, value := range values {
		if kind := r.URL.Query().Get("kind"); kind == "" || kind == string(value.Kind) {
			items = append(items, eventResponse(value))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": items})
}
