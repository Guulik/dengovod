package httptransport

import "net/http"

func (h *handler) salaryTemplate(w http.ResponseWriter, r *http.Request) {
	lines, err := h.app.SalaryTemplate(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	result := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		result = append(result, map[string]any{"goal_id": line.GoalID, "amount": line.Amount})
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": result})
}
