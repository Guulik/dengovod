package httptransport

import "net/http"

func (h *handler) syncIdentity(w http.ResponseWriter, r *http.Request) {
	id, err := h.app.DatasetID(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": userID(r), "dataset_id": id})
}
