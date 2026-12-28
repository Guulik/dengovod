package httptransport_test

import (
	"encoding/json"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
	"path/filepath"
	"testing"
	"time"
)

func TestGoalProgressHTTP(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	api := businessAPI{t: t, router: httptransport.NewRouter(app), now: &now}
	owner := api.login("progress")
	const path = "/savings/progress"
	api.call("GET", path, "", nil, 401)
	api.anchor(owner, 10000, "2026-07-11T05:00:00Z")
	version := func() string {
		return businessField[string](t, api.call("GET", "/savings/state", owner, nil, 200), "version")
	}
	r := api.call("POST", "/savings/create", owner, map[string]any{"command_id": uuid.NewString(), "name": "holiday", "expected_version": version()}, 200)
	id := businessField[string](t, r, "created_goal_id")
	initial := version()
	body := map[string]any{"command_id": uuid.NewString(), "goal_id": id, "expected_sequence": "0"}
	api.call("POST", path, owner, body, 400)
	for _, v := range []any{0, -1, 0.1, 9007199254740992, "20"} {
		body["target_kopecks"] = v
		api.call("POST", path, owner, body, 400)
	}
	body["target_kopecks"] = 1200
	api.call("POST", path, api.login("other"), body, 404)
	api.call("POST", path, owner, body, 200)
	if version() != initial {
		t.Fatal("target changed ledger version")
	}
	api.call("POST", "/savings/allocate", owner, map[string]any{"command_id": uuid.NewString(), "expected_version": initial, "lines": []any{map[string]any{"goal_id": id, "amount": 300}}}, 200)
	read := func() map[string]json.RawMessage {
		response := api.call("GET", path, owner, nil, 200)
		if businessField[string](t, response, "version") != version() {
			t.Fatal("inconsistent projection")
		}
		return businessField[[]map[string]json.RawMessage](t, response, "goals")[0]
	}
	item := read()
	if businessField[int](t, item, "percent") != 25 || businessField[string](t, item, "remaining_kopecks") != "900" {
		t.Fatal(item)
	}
	body["expected_sequence"] = "1"
	body["target_kopecks"] = 300
	body["command_id"] = uuid.NewString()
	api.call("POST", path, owner, body, 200)
	if !businessField[bool](t, read(), "reached") {
		t.Fatal("lowered target should change state")
	}
	body["expected_sequence"] = "2"
	body["target_kopecks"] = nil
	body["command_id"] = uuid.NewString()
	api.call("POST", path, owner, body, 200)
	if string(read()["percent"]) != "null" {
		t.Fatal("target not removed")
	}
}
