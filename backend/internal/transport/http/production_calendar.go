package httptransport

import (
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"github.com/go-chi/chi/v5"
	"net/http"
)

func (h *handler) productionCalendarYears(w http.ResponseWriter, r *http.Request) {
	years, err := h.app.ProductionCalendarYears(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available_years": years})
}
func (h *handler) productionCalendar(w http.ResponseWriter, r *http.Request) {
	year, err := productioncalendar.ParseYear(chi.URLParam(r, "year"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), "year")
		return
	}
	calendar, err := h.app.ProductionCalendar(r.Context(), year)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendar)
}
