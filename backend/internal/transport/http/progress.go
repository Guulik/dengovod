package httptransport

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/progress"
	"github.com/google/uuid"
)

func progressAmount(amount *int64) *string {
	if amount == nil {
		return nil
	}
	s := strconv.FormatInt(*amount, 10)
	return &s
}
func (h *handler) readGoalProgress(w http.ResponseWriter, r *http.Request) {
	version, goals, err := h.app.GoalProgress(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	rows := make([]map[string]any, 0, len(goals))
	for _, g := range goals {
		rows = append(rows, map[string]any{"goal_id": g.ID, "target_kopecks": progressAmount(g.Amount),
			"remaining_kopecks": progressAmount(g.Remaining), "percent": g.Percent,
			"reached": g.Reached, "sequence": strconv.FormatInt(g.Sequence, 10)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": version, "goals": rows})
}
func (h *handler) setGoalProgress(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !utf8.Valid(data) || !json.Valid(data) {
		writeError(w, 400, "BAD_REQUEST", "malformed JSON request", "")
		return
	}
	var c progress.Change
	var id, goal, expected string
	if err = operationObject(data, map[string]any{"command_id": &id, "goal_id": &goal,
		"target_kopecks": &c.Target, "expected_sequence": &expected}, nil); err != nil {
		respondError(w, err)
		return
	}
	if c.ID, err = uuid.Parse(id); err != nil || len(id) != 36 {
		respondError(w, domain.Validation("command_id", "invalid UUID"))
		return
	}
	if c.GoalID, err = uuid.Parse(goal); err != nil || len(goal) != 36 {
		respondError(w, domain.Validation("goal_id", "invalid UUID"))
		return
	}
	if c.Expected, err = strconv.ParseInt(expected, 10, 64); err != nil || strconv.FormatInt(c.Expected, 10) != expected {
		respondError(w, domain.Validation("expected_sequence", "invalid sequence"))
		return
	}
	seq, err := h.app.SetGoalTarget(r.Context(), userID(r), c)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"command_id": c.ID, "sequence": strconv.FormatInt(seq, 10)})
}
