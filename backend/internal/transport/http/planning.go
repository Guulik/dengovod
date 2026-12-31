package httptransport

import (
	"encoding/json"
	"net/http"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/planning"
)

func (h *handler) planning(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		respondError(w, domain.Validation("query", "unexpected query"))
		return
	}
	var purchases []planning.Purchase
	if r.Method == http.MethodPost {
		data, ok := commandBody(w, r)
		if !ok {
			return
		}
		var err error
		purchases, err = parsePlanning(data)
		if err != nil {
			respondError(w, err)
			return
		}
	}
	report, err := h.app.Planning(r.Context(), userID(r), purchases)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func parsePlanning(data []byte) ([]planning.Purchase, error) {
	var rows []json.RawMessage
	if err := operationObject(data, map[string]any{"purchases": &rows}, nil); err != nil {
		return nil, err
	}
	if len(rows) < 1 || len(rows) > 20 {
		return nil, domain.Validation("purchases", "expected 1 to 20 purchases")
	}
	out := make([]planning.Purchase, len(rows))
	for i, raw := range rows {
		var date string
		var goal *string
		if err := operationObject(raw, map[string]any{"date": &date, "goal_id": &goal, "amount_kopecks": &out[i].Amount}, nil); err != nil {
			return nil, err
		}
		var err error
		out[i].Date, err = domain.ParseDate(date)
		if err != nil {
			return nil, err
		}
		if goal != nil {
			out[i].GoalID, err = requestUUID("goal_id", *goal)
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
