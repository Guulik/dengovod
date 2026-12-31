package httptransport

import (
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/google/uuid"
)

func (h *handler) calculateCalendarCushion(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !utf8.Valid(data) || !json.Valid(data) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed JSON request", "")
		return
	}
	request, err := parseCalendarCushion(data)
	if err != nil {
		respondError(w, err)
		return
	}
	result, err := h.app.CalendarCushion(r.Context(), userID(r), request)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseCalendarCushion(data []byte) (forecast.CalendarCushionRequest, error) {
	q := forecast.CalendarCushionRequest{TargetDays: 90}
	var scenario, purchase json.RawMessage
	var reserve *int64
	var goal *uuid.UUID
	if err := operationObject(data, nil, map[string]any{
		"reserve_kopecks": &reserve, "goal_id": &goal,
		"target_days": &q.TargetDays, "scenario": &scenario,
	}); err != nil {
		return q, err
	}
	if (reserve == nil) == (goal == nil) || (goal != nil && *goal == uuid.Nil) {
		return q, domain.Validation("goal_id", "provide exactly one of reserve_kopecks and goal_id")
	}
	if goal != nil {
		q.GoalID = *goal
	}
	if reserve != nil {
		q.ReserveKopecks = *reserve
	}
	if scenario == nil {
		return q, nil
	}
	q.Scenario = &forecast.CushionScenario{}
	err := operationObject(scenario, nil, map[string]any{
		"reserve_kopecks": &q.Scenario.ReserveKopecks, "purchase": &purchase,
	})
	if err != nil || purchase == nil {
		return q, err
	}
	var day string
	p := &forecast.CushionPurchase{}
	if err := operationObject(purchase, map[string]any{
		"date": &day, "amount_kopecks": &p.AmountKopecks,
	}, nil); err != nil {
		return q, err
	}
	p.Date, err = domain.ParseDate(day)
	q.Scenario.Purchase = p
	return q, err
}
