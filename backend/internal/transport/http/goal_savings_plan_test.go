package httptransport_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const planPath = "/savings/plan"

func TestGoalSavingsPlanHTTP(t *testing.T) {
	base := newOperationDaysAPI(t)
	*base.now = time.Date(2025, 11, 30, 21, 0, 0, 0, time.UTC)
	api := savingsAPI{base, base.login("traveler")}
	goal, other := api.create("Vacation"), api.create("Reserve")
	read := func() savingsRow {
		t.Helper()
		p := api.call("GET", planPath+"?goal_id="+goal, api.token, nil, 200)
		if len(p) != 13 || businessField[string](t, p, "goal_id") != goal || string(p["version"]) != string(api.state()["version"]) {
			t.Fatal("inconsistent snapshot")
		}
		return p
	}
	first := read()
	if string(first["projections"]) != "[]" || string(first["sequence"]) != "\"0\"" || string(first["target_sequence"]) != "\"0\"" {
		t.Fatal("initial settings")
	}
	for _, key := range []string{"monthly_kopecks", "deadline", "target_kopecks", "from_creation", "from_today"} {
		if string(first[key]) != "null" {
			t.Fatalf("%s: expected null", key)
		}
	}
	*api.now = time.Date(2025, 12, 31, 21, 0, 0, 0, time.UTC)
	api.command("move", savingsBody{"from_goal_id": other, "to_goal_id": goal, "amount": 1_000_000}, 200)
	target := func(expected string, amount any) {
		t.Helper()
		api.call("POST", "/savings/progress", api.token, savingsBody{"goal_id": goal, "command_id": uuid.NewString(), "target_kopecks": amount, "expected_sequence": expected}, 200)
	}
	target("0", 31_000_000)
	before := api.state()
	save := func(expected string, monthly, deadline any) {
		t.Helper()
		id := uuid.NewString()
		res := api.call("POST", planPath, api.token, savingsBody{"command_id": id, "goal_id": goal, "expected_sequence": expected, "monthly_kopecks": monthly, "deadline": deadline}, 200)
		if len(res) != 2 || businessField[string](t, res, "command_id") != id || string(res["sequence"]) != string(read()["sequence"]) {
			t.Fatal("invalid receipt")
		}
	}
	save("0", 5_000_000, "2026-07-01")
	p := read()
	for key, want := range map[string]string{"today": "2026-01-01", "created_date": "2025-12-01", "balance_kopecks": "1000000", "target_kopecks": "31000000", "monthly_kopecks": "5000000", "sequence": "1", "target_sequence": "1", "deadline": "2026-07-01"} {
		if businessField[string](t, p, key) != want {
			t.Fatalf("%s: expected %s", key, want)
		}
	}
	projections := businessField[[]savingsRow](t, p, "projections")
	if len(projections) != 3 {
		t.Fatal("expected three estimates")
	}
	for i, want := range []string{"31000000", "61000000", "121000000"} {
		if businessField[int](t, projections[i], "months") != 6<<i || businessField[string](t, projections[i], "amount_kopecks") != want {
			t.Errorf("projection %d", i)
		}
	}
	check := func(p savingsRow, key, start string, n int, remaining, status, monthlyJSON string) {
		t.Helper()
		estimate := businessField[savingsRow](t, p, key)
		if len(estimate) != 5 || businessField[string](t, estimate, "start_date") != start || businessField[int](t, estimate, "contributions") != n ||
			businessField[string](t, estimate, "remaining_kopecks") != remaining || businessField[string](t, estimate, "status") != status || string(estimate["monthly_kopecks"]) != monthlyJSON {
			t.Fatalf("wrong %s: %s", key, p[key])
		}
	}
	check(p, "from_creation", "2025-12-01", 7, "31000000", "monthly", "\"4428572\"")
	check(p, "from_today", "2026-01-01", 6, "30000000", "monthly", "\"5000000\"")
	save("1", nil, "2025-12-01")
	p = read()
	check(p, "from_creation", "2025-12-01", 0, "31000000", "due_today", "null")
	check(p, "from_today", "2026-01-01", 0, "30000000", "overdue", "null")
	if string(p["projections"]) != "[]" {
		t.Fatal("monthly setting not cleared")
	}
	target("1", 1_000_000)
	p = read()
	check(p, "from_today", "2026-01-01", 0, "0", "reached", "\"0\"")
	if string(p["sequence"]) != "\"2\"" || string(p["target_sequence"]) != "\"2\"" {
		t.Fatal("wrong target revision")
	}
	target("2", nil)
	p = read()
	if string(p["target_sequence"]) != "\"3\"" || string(p["from_today"]) != "null" || string(p["from_creation"]) != "null" {
		t.Fatal("target removal lost")
	}
	save("2", 9_007_199_254_740_991, nil)
	p = read()
	if string(p["deadline"]) != "null" || businessField[string](t, businessField[[]savingsRow](t, p, "projections")[2], "amount_kopecks") != "216172782114783784" {
		t.Fatal("deadline removal or large projection")
	}
	save("3", nil, nil)
	p = read()
	if string(p["sequence"]) != "\"4\"" || string(p["monthly_kopecks"]) != "null" || string(p["deadline"]) != "null" || !reflect.DeepEqual(before, api.state()) {
		t.Fatal("clearing plan changed ledger or lost revision")
	}
}

func TestGoalSavingsPlanHTTPStrictAndPrivate(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("owner")}
	other := api.login("other")
	id := api.create("July")
	path := planPath + "?goal_id=" + id
	raw := func(method, path, token, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		api.router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || want != 200 && strings.Contains(w.Body.String(), id) {
			t.Fatalf("expected private %d, got %d", want, w.Code)
		}
	}
	raw("GET", path, "", "", 401)
	raw("POST", planPath, "", "", 401)
	raw("GET", path, other, "", 404)
	raw("GET", planPath+"?goal_id="+uuid.NewString(), api.token, "", 404)
	for _, bad := range []string{planPath, path + "&goal_id=" + id, path + "&other=1", planPath + "?goal_id=invalid"} {
		raw("GET", bad, api.token, "", 400)
	}
	body := savingsBody{"command_id": uuid.NewString(), "goal_id": id, "monthly_kopecks": 1, "deadline": "2026-07-11", "expected_sequence": "0"}
	for key, bad := range map[string][]any{
		"monthly_kopecks":   {0, -1, 0.5, "1", 1 << 53},
		"deadline":          {"2026-07-10", "2026-02-29", "0000-01-01", "10000-01-01", "26-07-11", true},
		"expected_sequence": {nil, "00", "-1", "9223372036854775808", 0},
	} {
		prev := body[key]
		delete(body, key)
		api.call("POST", planPath, api.token, body, 400)
		for _, value := range bad {
			body[key] = value
			api.call("POST", planPath, api.token, body, 400)
		}
		body[key] = prev
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	for _, suffix := range []string{",\"deadline\":null}", ",\"monthly_kopecks\":null}", ",\"extra\":0}", "} {}", "}" + strings.Repeat(" ", 1<<20)} {
		raw("POST", planPath, api.token, strings.TrimSuffix(valid, "}")+suffix, 400)
	}
	raw("POST", planPath, other, valid, 404)
	raw("POST", planPath, api.token, valid, 200)
	raw("GET", path, api.token, "", 200)
	api.command("archive", savingsBody{"goal_id": id}, 200)
	savingsError(t, api.call("GET", path, api.token, nil, 409), "GOAL_ARCHIVED")
	raw("POST", planPath, api.token, valid, 200)
	body["deadline"] = nil
	savingsError(t, api.call("POST", planPath, api.token, body, 409), "COMMAND_ID_REUSED")
	body["command_id"] = uuid.NewString()
	savingsError(t, api.call("POST", planPath, api.token, body, 409), "GOAL_ARCHIVED")
	api.command("restore", savingsBody{"goal_id": id}, 200)
	api.command("rename", savingsBody{"goal_id": id, "name": "Restored"}, 200)
	savingsError(t, api.call("POST", planPath, api.token, body, 409), "STALE_VERSION")
	p := api.call("GET", path, api.token, nil, 200)
	if string(p["sequence"]) != "\"1\"" || string(p["deadline"]) != "\"2026-07-11\"" {
		t.Fatal("archive lost plan settings")
	}
}
