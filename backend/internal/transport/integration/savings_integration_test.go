//go:build unix

package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/alshatilov/dengovod/backend/internal/transport/integration"
	"github.com/google/uuid"
)

const savingsURL = "/api/integration/v1/snapshot?from=2026-12-16&to=2026-12-16"

type savingsHTTP struct {
	path string
	db   *sqlite.Store
	app  *service.App
	v1   http.Handler
	keys *assistantaccess.Store
	now  time.Time
}

func openLedger(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func setupSavingsHTTP(t *testing.T) *savingsHTTP {
	t.Helper()
	dir := t.TempDir()
	h := &savingsHTTP{path: filepath.Join(dir, "fixture.db"), now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	h.db = openLedger(t, h.path)
	keys, err := assistantaccess.OpenOrCreate(h.path, filepath.Join(dir, "permissions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := keys.Close(); err != nil {
			t.Error(err)
		}
	})
	h.keys = keys
	h.bind()
	return h
}

func (h *savingsHTTP) bind() {
	h.app = service.New(h.db)
	h.app.Now = func() time.Time { return h.now }
	h.v1 = integration.NewRouter(h.app, func(ctx context.Context, key string) (uuid.UUID, uuid.UUID, error) {
		dataset, err := h.db.DatasetID(ctx)
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		return h.keys.Authenticate(ctx, key, dataset, h.now)
	})
}

func (h *savingsHTTP) profile(t *testing.T, name string, amount int64) (uuid.UUID, string) {
	t.Helper()
	dataset, err := h.db.DatasetID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := h.app.Login(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.app.SetAnchor(t.Context(), u.ID, amount, h.now); err != nil {
		t.Fatal(err)
	}
	key, err := h.keys.Issue(t.Context(), u.ID, dataset, h.now, 48*time.Hour)
	if err != nil {
		t.Fatal("cannot issue fixture credential")
	}
	return u.ID, key
}

func savingsRequest(handler http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func (h *savingsHTTP) snapshot(key string) *httptest.ResponseRecorder {
	return savingsRequest(h.v1, "GET", savingsURL, key, "")
}

func checkV1(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("snapshot status or headers: got HTTP %d, want %d with no-store JSON", w.Code, want)
	}
	if want == 503 {
		var answer map[string]any
		expected := map[string]any{"error": map[string]any{"code": "SERVICE_UNAVAILABLE", "message": "snapshot unavailable"}}
		if json.Unmarshal(w.Body.Bytes(), &answer) != nil || !reflect.DeepEqual(answer, expected) {
			t.Fatal("denial must contain only the generic error")
		}
	}
}

func checkLegacy(t *testing.T, w *httptest.ResponseRecorder, amount int64) []byte {
	t.Helper()
	checkV1(t, w, 200)
	var result service.AssistantSnapshot
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Version != 1 || result.Balance.Actual == nil || result.Balance.Actual.Amount != amount ||
		result.Balance.Estimated == nil || result.Balance.Estimated.Amount != amount || len(result.Cashflow) != 1 || result.Forecast == nil ||
		result.Forecast.CurrentBalance.Amount != amount || result.Capabilities.Savings || result.Capabilities.Transfers || result.Capabilities.Writes {
		t.Fatal("incomplete or wrong owner's snapshot")
	}
	return w.Body.Bytes()
}

func (h *savingsHTTP) apply(t *testing.T, owner uuid.UUID, cmd savings.Command) uuid.UUID {
	t.Helper()
	state, err := h.db.SavingsState(t.Context(), owner, h.app.Now)
	if err != nil {
		t.Fatal(err)
	}
	cmd.ID, cmd.ExpectedVersion = uuid.New(), state.Version
	r, err := h.db.ApplySavings(t.Context(), owner, cmd, h.app.Now)
	if err != nil {
		t.Fatalf("%s: %v", cmd.Kind, err)
	}
	return r.CreatedGoalID
}

func TestSavingsIntegrationV1IsolationAndReopen(t *testing.T) {
	h := setupSavingsHTTP(t)
	a, keyA := h.profile(t, "a", 10_000)
	_, keyB := h.profile(t, "b", 20_001)
	checkLegacy(t, h.snapshot(keyA), 10_000)
	before := checkLegacy(t, h.snapshot(keyB), 20_001)
	g := h.apply(t, a, savings.Command{Kind: savings.KindCreate, Name: "private-goal"})
	checkV1(t, h.snapshot(keyA), 503)
	if !bytes.Equal(before, checkLegacy(t, h.snapshot(keyB), 20_001)) {
		t.Fatal("first goal affected another profile")
	}
	h.apply(t, a, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: g, Amount: 3_000}}})
	h.apply(t, a, savings.Command{Kind: savings.KindReturn, GoalID: g, Amount: 3_000})
	h.now = h.now.Add(24 * time.Hour)
	for _, reopen := range []bool{false, true} {
		if reopen {
			if err := h.db.Close(); err != nil {
				t.Fatal(err)
			}
			h.db = openLedger(t, h.path)
			h.bind()
		}
		state, err := h.db.SavingsState(t.Context(), a, h.app.Now)
		if err != nil || state.InGoals != 0 || state.Free == nil || *state.Free != 10_000 {
			t.Fatal("round trip did not restore free funds")
		}
		checkV1(t, h.snapshot(keyA), 503)
		checkLegacy(t, h.snapshot(keyB), 20_001)
	}
}

func TestSavingsIntegrationV1ReadFailure(t *testing.T) {
	for _, table := range []string{"savings_pockets", "savings_transfers"} {
		t.Run(table, func(t *testing.T) {
			h := setupSavingsHTTP(t)
			owner, key := h.profile(t, "reader", 10_000)
			before := checkLegacy(t, h.snapshot(key), 10_000)
			// Only the presence check is broken. UI identity and the
			// previously readable legacy financial rows stay intact.
			db, err := sql.Open("sqlite", h.path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("ALTER TABLE " + table + " RENAME TO unavailable_table"); err != nil {
				t.Fatal(err)
			}
			checkV1(t, h.snapshot(key), 503)
			day := domain.DateFromTime(h.now).AddDays(1)
			if raw, err := h.app.AssistantSnapshotJSON(t.Context(), owner, day, day); err == nil || len(raw) != 0 {
				t.Fatal("service fell back to a partial snapshot")
			}
			if _, err = db.Exec("ALTER TABLE unavailable_table RENAME TO " + table); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, checkLegacy(t, h.snapshot(key), 10_000)) {
				t.Fatal("snapshot changed after restoring read access")
			}
		})
	}
}

func TestSavingsIntegrationV1ConcurrentFirstGoal(t *testing.T) {
	h := setupSavingsHTTP(t)
	owner, key := h.profile(t, "concurrent", 30_000)
	before := checkLegacy(t, h.snapshot(key), 30_000)
	writer := openLedger(t, h.path)
	clock := h.app.Now
	state, err := writer.SavingsState(t.Context(), owner, clock)
	if err != nil {
		t.Fatal(err)
	}
	cmd := savings.Command{ID: uuid.New(), ExpectedVersion: state.Version, Kind: savings.KindCreate, Name: "concurrent-goal"}

	// Pause at as_of, after the read transaction but before serialization.
	// The second connection must commit before the first response can finish.
	reading, committed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.app.Now = func() time.Time {
		once.Do(func() {
			close(reading)
			select {
			case <-committed:
			case <-t.Context().Done():
			}
		})
		return clock()
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h.snapshot(key) }()
	select {
	case <-reading:
	case <-done:
		t.Fatal("request finished before snapshot clock")
	case <-time.After(3 * time.Second):
		t.Fatal("read did not reach snapshot clock")
	}
	_, err = writer.ApplySavings(t.Context(), owner, cmd, clock)
	close(committed)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-done:
		if w.Code == 503 {
			checkV1(t, w, 503)
		} else if !bytes.Equal(before, checkLegacy(t, w, 30_000)) {
			t.Fatal("torn snapshot during first goal creation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot did not finish")
	}
	checkV1(t, h.snapshot(key), 503)
}

func TestSavingsIntegrationNoPublicCommands(t *testing.T) {
	h := setupSavingsHTTP(t)
	owner, key := h.profile(t, "routes", 10_000)
	g := h.apply(t, owner, savings.Command{Kind: savings.KindCreate, Name: "private-goal"})
	h.apply(t, owner, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: g, Amount: 3_000}}})
	ui := httptransport.NewRouter(h.app)
	before, err := h.db.SavingsState(t.Context(), owner, h.app.Now)
	if err != nil {
		t.Fatal(err)
	}
	// Stage 3 exposes goals to UI sessions only. A previously issued
	// finance:read key grants neither UI access nor new v1 routes.
	checkV1(t, h.snapshot(key), http.StatusServiceUnavailable)
	checkV1(t, savingsRequest(h.v1, "POST", savingsURL, key, `{"amount":1}`), http.StatusMethodNotAllowed)
	for _, route := range []struct{ method, path string }{
		{"GET", "/savings/state"}, {"GET", "/savings/progress"}, {"POST", "/savings/progress"},
		{"POST", "/savings/create"}, {"POST", "/savings/rename"}, {"POST", "/savings/restore"},
		{"POST", "/savings/archive"}, {"POST", "/savings/allocate"}, {"POST", "/savings/return"},
		{"POST", "/savings/move"}, {"POST", "/savings/reconcile"}, {"POST", "/savings/preview"},
		{"POST", "/operations/confirm"}, {"POST", "/operations/unconfirm"},
	} {
		for _, prefix := range []string{"/api/integration/v1", "/api/v1"} {
			checkV1(t, savingsRequest(h.v1, route.method, prefix+route.path, key, ""), http.StatusNotFound)
		}
		w := savingsRequest(ui, route.method, "/api/v1"+route.path, key, "")
		if w.Code != 401 || w.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(w.Body.String(), "private-goal") || strings.Contains(w.Body.String(), g.String()) {
			t.Fatalf("UI did not reject a legacy key for %s %s", route.method, route.path)
		}
	}
	for _, suffix := range []string{"/savings", "/savings/spend", "/savings/goals", "/goals"} {
		for _, method := range []string{"GET", "POST"} {
			if savingsRequest(ui, method, "/api/v1"+suffix, owner.String(), "").Code != 404 ||
				savingsRequest(h.v1, method, "/api/integration/v1"+suffix, key, "").Code != 404 {
				t.Fatalf("unexpected route %s %s", method, suffix)
			}
		}
	}
	w := savingsRequest(ui, "POST", "/api/v1/balance/anchor", owner.String(), `{"amount":{"amount":1,"currency":"RUB"}}`)
	var conflict struct{ Error struct{ Code string } }
	if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &conflict) != nil || conflict.Error.Code != "SCOPE_REQUIRED" {
		t.Fatal("legacy UI anchor bypassed explicit free reconciliation")
	}
	after, err := h.db.SavingsState(t.Context(), owner, h.app.Now)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("HTTP attempts changed state or revision")
	}
}

// A damaged migration marker on a live, already migrated fixture must not
// make the read path reinterpret an owner with goals as a legacy profile.
func TestSavingsIntegrationV1MissingMigrationMarker(t *testing.T) {
	h := setupSavingsHTTP(t)
	owner, key := h.profile(t, "marker", 10_000)
	g := h.apply(t, owner, savings.Command{Kind: savings.KindCreate, Name: "private-goal"})
	h.apply(t, owner, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: g, Amount: 3_000}}})
	checkV1(t, h.snapshot(key), 503)
	db, err := sql.Open("sqlite", h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.Exec("DELETE FROM schema_migrations WHERE version=5")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatal("missing fixture marker")
	}
	checkV1(t, h.snapshot(key), 503)
}
