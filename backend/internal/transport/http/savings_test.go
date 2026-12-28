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

type savingsRow = map[string]json.RawMessage
type savingsBody = map[string]any

type savingsAPI struct {
	businessAPI
	token string
}

func (api savingsAPI) state() savingsRow {
	api.t.Helper()
	return api.call("GET", "/savings/state", api.token, nil, 200)
}

func (api savingsAPI) command(action string, fields savingsBody, status int) savingsRow {
	api.t.Helper()
	fields["command_id"] = uuid.NewString()
	fields["expected_version"] = businessField[string](api.t, api.state(), "version")
	return api.call("POST", "/savings/"+action, api.token, fields, status)
}

func (api savingsAPI) create(name string) string {
	api.t.Helper()
	return businessField[string](api.t, api.command("create", savingsBody{"name": name}, 200), "created_goal_id")
}

func savingsError(t *testing.T, result savingsRow, code string) {
	t.Helper()
	if got := businessField[string](t, businessField[savingsRow](t, result, "error"), "code"); got != code {
		t.Fatalf("got %s, want %s", got, code)
	}
}

func TestSavingsHTTPTransfersAndReceipt(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("savings-owner")}
	other := savingsAPI{base, base.login("other")}
	initial := api.state()
	if len(initial) != 12 || string(initial["free"]) != "null" || string(initial["total"]) != "null" ||
		string(initial["goals"]) != "[]" || string(initial["plans"]) != "[]" || businessField[string](t, initial, "status") != "ANCHOR_REQUIRED" {
		t.Fatal("missing anchor must not produce a zero balance")
	}
	a, b := api.create("  Аренда "), api.create("Отпуск")
	savingsError(t, api.command("create", savingsBody{"name": "АРЕНДА"}, 409), "GOAL_NAME_TAKEN")
	other.command("rename", savingsBody{"goal_id": a, "name": "foreign"}, 404)
	api.command("rename", savingsBody{"goal_id": b, "name": "Резерв"}, 200)
	api.command("archive", savingsBody{"goal_id": b}, 200)
	savingsError(t, api.command("create", savingsBody{"name": "Резерв"}, 409), "GOAL_NAME_TAKEN")
	api.command("restore", savingsBody{"goal_id": b}, 200)
	api.command("reconcile", savingsBody{"amount": 100_000}, 200)
	allocation := savingsBody{"lines": []savingsBody{{"goal_id": a, "amount": 30_000}, {"goal_id": b, "amount": 20_000}}}
	receipt := api.command("allocate", allocation, 200)
	if len(receipt) != 4 || string(receipt["created_goal_id"]) != "null" || businessField[string](t, receipt, "command_id") != allocation["command_id"] ||
		businessField[string](t, receipt, "executed_at") != api.now.UTC().Format(time.RFC3339Nano) {
		t.Fatal("wrong transfer receipt")
	}
	savingsError(t, api.command("archive", savingsBody{"goal_id": a}, 409), "GOAL_NOT_EMPTY")
	api.command("return", savingsBody{"goal_id": a, "amount": 5000}, 200)
	api.command("move", savingsBody{"from_goal_id": b, "to_goal_id": a, "amount": 25_000}, 200)
	*api.now = api.now.Add(24 * time.Hour)
	replayed := api.call("POST", "/savings/allocate", api.token, allocation, 200)
	if !reflect.DeepEqual(receipt, replayed) {
		t.Fatal("replay across midnight changed the receipt")
	}
	allocation["lines"] = []savingsBody{{"goal_id": a, "amount": 1}}
	savingsError(t, api.call("POST", "/savings/allocate", api.token, allocation, 409), "COMMAND_ID_REUSED")
	allocation["command_id"] = uuid.NewString()
	savingsError(t, api.call("POST", "/savings/allocate", api.token, allocation, 409), "STALE_VERSION")
	state := api.state()
	businessMoney(t, state, "free", 55_000)
	businessMoney(t, state, "in_goals", 45_000)
	businessMoney(t, state, "total", 100_000)
	for _, goal := range businessField[[]savingsRow](t, state, "goals") {
		want := map[string]int64{"Аренда": 50_000, "Резерв": -5000}[businessField[string](t, goal, "name")]
		businessMoney(t, goal, "balance", want)
		businessMoney(t, goal, "forecast", want)
	}
}

func TestSavingsHTTPPreviewSourcesAndUndo(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("sources")}
	api.command("reconcile", savingsBody{"amount": 70_000}, 200)
	a, b := api.create("План"), api.create("Оплата")
	api.command("allocate", savingsBody{"lines": []savingsBody{{"goal_id": b, "amount": 1000}}}, 200)
	plan := savingsBody{"goal_id": a, "date": "2026-07-11", "kind": "EXPENSE", "necessity": "REQUIRED", "amount": savingsBody{"amount": 1000, "currency": "RUB"}, "comment": "Билеты", "category_id": nil}
	created := api.call("POST", "/operations/create", api.token, savingsBody{"funding_aware": true, "command_id": uuid.NewString(), "plan": plan}, 200)
	key := businessField[string](t, created, "operation_id")
	savingsError(t, api.command("archive", savingsBody{"goal_id": a}, 409), "GOAL_HAS_PLANS")
	state := api.state()
	version := businessField[string](t, state, "version")
	preview := savingsBody{"expected_version": version, "goal_id": a, "amount": 2000, "scheduled_date": "2026-07-11", "necessity": "REQUIRED"}
	check := func(want int64, n int) {
		t.Helper()
		result := api.call("POST", "/savings/preview", api.token, preview, 200)
		businessMoney(t, result, "forecast", want)
		if len(businessField[[]savingsRow](t, result, "plans")) != n {
			t.Fatal("wrong breakdown")
		}
	}
	check(-3000, 1)
	preview["operation_id"] = key
	check(-2000, 0)
	preview["necessity"] = "OPTIONAL"
	check(0, 0)
	if !reflect.DeepEqual(state, api.state()) {
		t.Fatal("preview mutated the financial state")
	}
	confirm := savingsBody{"funding_aware": true, "command_id": uuid.NewString(), "operation_id": key, "expected_version": businessField[string](t, state, "revision"),
		"fact": savingsBody{"goal_id": b, "effective_at": "2026-07-11T09:00:00Z"}}
	api.call("POST", "/operations/confirm", api.token, confirm, 200)
	savingsError(t, api.call("POST", "/savings/preview", api.token, preview, 409), "STALE_VERSION")
	for _, view := range []string{"", "&view=operations"} {
		cal := api.call("GET", "/calendar?from=2026-07-11&to=2026-07-11"+view, api.token, nil, 200)
		day := businessField[[]savingsRow](t, cal, "days")[0]
		events := businessField[[]savingsRow](t, day, "events")
		if len(events) != 1 || businessField[string](t, events[0], "planned_goal_id") != a || businessField[string](t, events[0], "funded_goal_id") != b {
			t.Fatal("calendar lost the planned or actual funding source")
		}
	}
	api.command("archive", savingsBody{"goal_id": a}, 200)
	api.command("archive", savingsBody{"goal_id": b}, 200)
	before := api.state()
	undo := savingsBody{"funding_aware": true, "command_id": uuid.NewString(), "operation_id": key, "expected_version": businessField[string](t, before, "revision"), "restore_archived_goal_ids": []string{a}}
	savingsError(t, api.call("POST", "/operations/unconfirm", api.token, undo, 409), "GOAL_ARCHIVED")
	undo["restore_archived_goal_ids"] = []string{a, a}
	api.call("POST", "/operations/unconfirm", api.token, undo, 400)
	if !reflect.DeepEqual(before, api.state()) {
		t.Fatal("incomplete consent partially restored goals")
	}
	undo["restore_archived_goal_ids"] = []string{a, b}
	receipt := api.call("POST", "/operations/unconfirm", api.token, undo, 200)
	after := api.state()
	businessMoney(t, after, "free", 69_000)
	businessMoney(t, after, "total", 70_000)
	plans := businessField[[]savingsRow](t, after, "plans")
	if len(plans) != 1 || businessField[string](t, plans[0], "operation_id") != key || businessField[string](t, plans[0], "goal_id") != a {
		t.Fatal("original plan not restored exactly once")
	}
	for _, goal := range businessField[[]savingsRow](t, after, "goals") {
		if string(goal["archived_at"]) != "null" {
			t.Fatal("goal left archived")
		}
		if businessField[string](t, goal, "id") == a {
			businessMoney(t, goal, "balance", 0)
			businessMoney(t, goal, "forecast", -1000)
		} else {
			businessMoney(t, goal, "balance", 1000)
		}
	}
	confirm["command_id"], confirm["expected_version"] = uuid.NewString(), businessField[string](t, after, "revision")
	api.call("POST", "/operations/confirm", api.token, confirm, 200)
	if !reflect.DeepEqual(receipt, api.call("POST", "/operations/unconfirm", api.token, undo, 200)) {
		t.Fatal("undo replay lost original receipt")
	}
	businessMoney(t, api.state(), "in_goals", 0)
}

func TestSavingsHTTPStrictAndPrivate(t *testing.T) {
	api := newOperationDaysAPI(t)
	token := api.login("strict")
	post := func(action, bearer, body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/savings/"+action, strings.NewReader(body))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		api.router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s: got %d, want %d with private response", action, w.Code, want)
		}
	}
	for _, action := range []string{"create", "rename", "restore", "archive", "allocate", "move", "return", "reconcile", "preview"} {
		post(action, "", "{", 401)
	}
	prefix := `{"command_id":"` + uuid.NewString() + `","expected_version":"v",`
	for _, payload := range []string{
		`"amount":null}`, `"amount":1.0}`, `"amount":"1"}`, `"amount":1,"amount":2}`, `"amount":1,"owner":"private"}`,
		`"amount":1,"anchored_at":"private"}`, `"amount":1}{}`, `"amount":1}` + strings.Repeat(" ", 1<<20), `"amount":9007199254740992}`,
	} {
		post("reconcile", token, prefix+payload, 400)
	}
	post("allocate", token, prefix+`"lines":[{"goal_id":"`+uuid.NewString()+`","amount":1,"amount":2}]}`, 400)
	post("return", token, prefix+`"goal_id":null,"amount":1}`, 400)
	post("preview", token, `{"expected_version":"v","goal_id":"`+uuid.NewString()+`","scheduled_date":"2026-07-11","amount":1,"necessity":"OPTIONAL","operation_id":null}`, 400)
}

func TestSavingsFundingAwareBoundary(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("legacy")}
	plan := savingsBody{"date": "2026-07-11", "kind": "EXPENSE", "necessity": "REQUIRED",
		"amount": savingsBody{"amount": 10, "currency": "RUB"}, "comment": "legacy", "category_id": nil}
	create := savingsBody{"command_id": uuid.NewString(), "plan": plan}
	send := func(action string, body savingsBody, status int) savingsRow {
		t.Helper()
		return api.call("POST", "/operations/"+action, api.token, body, status)
	}
	legacy := send("create", create, 200)
	goal := api.create("Резерв")
	if !reflect.DeepEqual(legacy, send("create", create, 200)) {
		t.Fatal("legacy receipt lost after enabling goals")
	}
	create["command_id"] = uuid.NewString()
	savingsError(t, send("create", create, 409), "CLIENT_UPDATE_REQUIRED")
	plan["goal_id"] = nil
	send("create", create, 400)
	plan["goal_id"] = goal
	send("create", create, 400)
	create["funding_aware"] = true
	delete(plan, "goal_id")
	send("create", create, 400)
	plan["goal_id"] = nil
	fact := savingsBody{"effective_at": "2026-07-11T09:00:00Z"}
	create["fact"] = fact
	send("create", create, 400)
	fact["goal_id"] = goal
	fact["counts_toward_day_budget"] = true
	send("create", create, 400)
	fact["goal_id"] = uuid.Nil.String()
	send("create", create, 400)
	fact["goal_id"] = nil
	free := send("create", create, 200)
	cal := api.call("GET", "/calendar?from=2026-07-11&to=2026-07-11&view=operations", api.token, nil, 200)
	day := businessField[[]savingsRow](t, cal, "days")[0]
	events := businessField[[]savingsRow](t, day, "events")
	if len(events) != 2 {
		t.Fatal("unexpected operation count")
	}
	for _, event := range events {
		if string(event["planned_goal_id"]) != "null" || string(event["funded_goal_id"]) != "null" {
			t.Fatal("free sources must be explicit null")
		}
	}
	confirm := savingsBody{"command_id": uuid.NewString(), "expected_version": businessField[string](t, free, "version"),
		"operation_id": businessField[string](t, legacy, "operation_id"), "fact": fact}
	send("confirm", confirm, 400)
	delete(fact, "goal_id")
	savingsError(t, send("confirm", confirm, 409), "CLIENT_UPDATE_REQUIRED")
	confirm["funding_aware"] = true
	send("confirm", confirm, 400)
	fact["goal_id"], fact["counts_toward_day_budget"] = goal, false
	send("confirm", confirm, 200)
	businessMoney(t, api.state(), "in_goals", -10)
}
