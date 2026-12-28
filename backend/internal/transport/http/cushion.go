package httptransport

import (
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func calculateCushion(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !utf8.Valid(data) || !json.Valid(data) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed JSON request", "")
		return
	}
	var reserve, expenses30d int64
	if err := operationObject(data, map[string]any{
		"reserve_kopecks": &reserve, "expenses_30d_kopecks": &expenses30d,
	}, nil); err != nil {
		respondError(w, err)
		return
	}
	result, err := domain.CalculateCushion(reserve, expenses30d)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		FullDays         int64  `json:"full_days,string"`
		CurrentMilestone *int64 `json:"current_milestone"`
		NextMilestone    *int64 `json:"next_milestone"`
		RemainingKopecks *int64 `json:"remaining_kopecks,string"`
	}{result.FullDays, result.CurrentMilestone, result.NextMilestone, result.RemainingKopecks})
}
