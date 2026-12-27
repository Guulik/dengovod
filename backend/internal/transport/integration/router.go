// Package integration serves the local read-only API independently of the UI.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

const (
	snapshotPath   = "/api/integration/v1/snapshot"
	maxQueryBytes  = 256
	requestTimeout = 5 * time.Second
)

type handler struct {
	app          *service.App
	authenticate func(context.Context, string) (uuid.UUID, uuid.UUID, error)
	limits       requestLimits
}

func NewRouter(app *service.App, authenticate func(context.Context, string) (uuid.UUID, uuid.UUID, error)) http.Handler {
	return &handler{app: app, authenticate: authenticate}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	defer func() {
		if recover() != nil {
			unavailable(w)
		}
	}()

	// No path cleaning, redirects, automatic HEAD or UI middleware.
	if r.URL.EscapedPath() != snapshotPath {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "resource not found")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only GET is supported")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	owner, ok := h.authorize(ctx, w, r)
	if !ok {
		return
	}
	if hasBody(r) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body is not allowed")
		return
	}
	from, to, ok := parseRange(r.URL.RawQuery)
	if !ok {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "provide only from and to as YYYY-MM-DD")
		return
	}

	body, err := h.app.AssistantSnapshotJSON(ctx, owner, from, to)
	if ctx.Err() != nil {
		unavailable(w)
		return
	}
	if err != nil {
		problem, _ := errors.AsType[*domain.DomainError](err)
		switch {
		case problem != nil && problem.Code == "CALCULATION_OVERFLOW":
			writeError(w, http.StatusConflict, "CALCULATION_OVERFLOW", "financial calculation exceeds the supported money range")
		case problem != nil && errors.Is(err, domain.ErrValidation) && (problem.Field == "range" || problem.Field == "to"):
			writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "invalid or oversized snapshot range, correct or reduce the range")
		default:
			unavailable(w)
		}
		return
	}
	// The service checks these exact bytes against MaxAssistantSnapshotBytes.
	_, _ = w.Write(body)
}

func (h *handler) authorize(ctx context.Context, w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	if h.app == nil || h.authenticate == nil || ctx.Err() != nil {
		unavailable(w)
		return uuid.Nil, false
	}
	var owner, id uuid.UUID
	err := assistantaccess.ErrInvalidToken
	if headers := r.Header.Values("Authorization"); len(headers) == 1 {
		scheme, token, _ := strings.Cut(headers[0], " ")
		if strings.EqualFold(scheme, "Bearer") && token != "" && !strings.ContainsAny(token, " \t\r\n,") {
			owner, id, err = h.authenticate(ctx, token)
		}
	}
	switch {
	case ctx.Err() != nil:
		unavailable(w)
	case errors.Is(err, assistantaccess.ErrInvalidToken), errors.Is(err, assistantaccess.ErrInsufficientScope):
		if !h.limits.allow(uuid.Nil) {
			tooManyRequests(w)
		} else if errors.Is(err, assistantaccess.ErrInsufficientScope) {
			writeError(w, http.StatusForbidden, "INSUFFICIENT_SCOPE", "finance:read scope required")
		} else {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid bearer token")
		}
	case err != nil || owner == uuid.Nil || id == uuid.Nil:
		unavailable(w)
	case !h.limits.allow(id):
		tooManyRequests(w)
	default:
		return owner, true
	}
	return uuid.Nil, false
}

func hasBody(r *http.Request) bool {
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		return true
	}
	if r.Body == nil || r.Body == http.NoBody {
		return false
	}
	var probe [1]byte
	_, err := io.ReadFull(r.Body, probe[:])
	return err != io.EOF
}

func parseRange(raw string) (from, to domain.CalendarDate, ok bool) {
	if len(raw) > maxQueryBytes {
		return
	}
	q, err := url.ParseQuery(raw)
	if err != nil || len(q) != 2 || len(q["from"]) != 1 || len(q["to"]) != 1 {
		return
	}
	from, fromErr := domain.ParseDate(q.Get("from"))
	to, toErr := domain.ParseDate(q.Get("to"))
	return from, to, fromErr == nil && toErr == nil
}

func unavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "snapshot unavailable")
}

func tooManyRequests(w http.ResponseWriter) {
	writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many requests")
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]map[string]string{"error": {"code": code, "message": message}})
}
