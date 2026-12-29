package httptransport

import (
	"net/http"
	"net/url"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func (h *handler) getAnalytics(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || (len(query) != 0 && (len(query) != 1 || len(query["month"]) != 1 || query.Get("month") == "")) {
		respondError(w, domain.Validation("month", "expected one month in YYYY-MM format"))
		return
	}
	report, err := h.app.Analytics(r.Context(), userID(r), query.Get("month"))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
