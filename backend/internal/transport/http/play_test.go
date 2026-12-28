package httptransport_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

func TestPlayHTTPSelectionAndFlags(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flags.yaml")
	set := func(flags string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(flags), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const all = "boss: true\nachievements: true\nchallenges: true\n"
	set(all)
	db, err := sqlite.Open(filepath.Join(dir, "play.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := service.New(db, service.WithRules(rules.New(path)))
	now := time.Date(2026, 7, 11, 20, 59, 59, 0, time.UTC)
	app.Now = func() time.Time { return now }
	base := businessAPI{t: t, router: httptransport.NewRouter(app), now: &now}
	api := savingsAPI{base, base.login("player")}
	api.settings(api.token, 100, "END_OF_MONTH", "")
	api.command("reconcile", savingsBody{"amount": 100_000}, 200)
	goal := api.create("Резерв")
	target := func(seq string, amount int) {
		t.Helper()
		api.call("POST", "/savings/progress", api.token, savingsBody{"command_id": uuid.NewString(), "expected_sequence": seq, "goal_id": goal, "target_kopecks": amount}, 200)
	}
	target("0", 1300)
	allocate := func(amount int) {
		t.Helper()
		api.command("allocate", savingsBody{"lines": []savingsBody{{"goal_id": goal, "amount": amount}}}, 200)
	}
	allocate(1000)
	before := api.state()
	get := func() savingsRow {
		t.Helper()
		return api.call("GET", "/play", api.token, nil, 200)
	}
	version := func() string { return businessField[string](t, get(), "version") }
	send := func(action string, fields savingsBody, status int) savingsBody {
		t.Helper()
		if fields == nil {
			fields = savingsBody{}
		}
		fields["command_id"], fields["expected_version"], fields["action"] = uuid.NewString(), version(), action
		answer := api.call("POST", "/play", api.token, fields, status)
		if status == 200 && (len(answer) != 2 || businessField[string](t, answer, "version") != version() || businessField[string](t, answer, "command_id") != fields["command_id"]) {
			t.Fatal("wrong receipt")
		}
		return fields
	}
	view := get()
	if string(view["enabled"]) != "false" || string(view["boss_goal_id"]) != "null" || string(view["badges"]) != "[]" || string(view["challenges"]) != "[]" || string(view["financial_version"]) != string(before["version"]) {
		t.Fatal("defaults or snapshot mismatch")
	}
	start := func() savingsBody {
		return savingsBody{"goal_id": goal, "expected_financial_version": businessField[string](t, api.state(), "version"), "expected_target_sequence": "1"}
	}
	send("boss", start(), 409)
	send("enable", nil, 200)
	old := start()
	old["expected_target_sequence"] = "0"
	send("boss", old, 409)
	old = start()
	old["expected_financial_version"] = "outdated"
	send("boss", old, 409)
	body := send("boss", start(), 200)
	if businessField[string](t, get(), "boss_goal_id") != goal {
		t.Fatal("boss not selected")
	}
	save := start()
	save["deadline"] = "2026-07-10"
	send("save", save, 400)
	save["deadline"] = "2026-07-11"
	send("save", save, 200)
	send("save", save, 409)
	run := start()
	delete(run, "expected_target_sequence")
	run["extra_days"] = 357
	send("runway", run, 400)
	run["extra_days"] = 3
	send("runway", run, 200)
	if !reflect.DeepEqual(before, api.state()) {
		t.Fatal("play wrote financial data")
	}
	view = get()
	badges := businessField[[]savingsRow](t, view, "badges")
	if len(badges) != 2 || businessField[string](t, badges[0], "kind") != "quarter" || businessField[string](t, badges[1], "kind") != "half" ||
		businessField[string](t, badges[0], "goal_id") != goal || businessField[string](t, badges[0], "earned_at") != "2026-07-11T23:59:59+03:00" {
		t.Fatal("wrong badge history")
	}
	check := func(days int, runStatus, saveStatus string) {
		t.Helper()
		rows := businessField[[]savingsRow](t, get(), "challenges")
		if len(rows) != 2 {
			t.Fatal("expected both challenges")
		}
		for _, c := range rows {
			if businessField[string](t, c, "kind") == "save" {
				if businessField[string](t, c, "status") != saveStatus || businessField[string](t, c, "target_kopecks") != "1300" || businessField[string](t, c, "deadline") != "2026-07-11" {
					t.Fatalf("wrong frozen target: %s", c)
				}
			} else if businessField[string](t, c, "status") != runStatus || businessField[int](t, c, "initial_days") != 10 || businessField[int](t, c, "extra_days") != 3 || businessField[int](t, c, "current_days") != days {
				t.Fatalf("wrong runway: %s", c)
			}
		}
	}
	check(10, "active", "active")
	target("1", 1000)
	check(10, "active", "active")
	allocate(300)
	check(13, "success", "success")
	now = now.Add(time.Second)
	check(13, "success", "expired")
	api.command("return", savingsBody{"goal_id": goal, "amount": 100}, 200)
	check(12, "active", "expired")
	send("disable", nil, 200)
	hidden := func() {
		t.Helper()
		view := get()
		if string(view["badges"]) != "[]" || businessField[string](t, view, "boss_goal_id") != goal {
			t.Fatal("hidden play lost selection or showed awards")
		}
		rows := businessField[[]savingsRow](t, view, "challenges")
		if len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 2 {
			t.Fatal("disabled challenge exposed metrics")
		}
	}
	hidden()
	send("enable", nil, 200)
	check(12, "active", "expired")
	set("boss: false\nachievements: false\nchallenges: false\n")
	hidden()
	set("invalid: [")
	hidden()
	send("boss", start(), 409)
	api.call("POST", "/play", api.token, body, 200) // exact replay before flag and version
	send("stop_boss", nil, 200)
	send("stop_save", nil, 200)
	send("stop_runway", nil, 200)
	if string(get()["boss_goal_id"]) != "null" || string(get()["challenges"]) != "[]" {
		t.Fatal("disabled options could not be stopped")
	}
	set(all)
	if !reflect.DeepEqual(badges, businessField[[]savingsRow](t, get(), "badges")) {
		t.Fatal("history lost or recomputed from lowered target")
	}
}

func TestPlayStrictAuthAndIsolation(t *testing.T) {
	api := newOperationDaysAPI(t)
	a, b := savingsAPI{api, api.login("a")}, savingsAPI{api, api.login("b")}
	foreign := a.create("same")
	b.create("same")
	call := func(method, bearer, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/play", strings.NewReader(body))
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		api.router.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), foreign) {
			t.Fatalf("expected private %d, got %d", want, w.Code)
		}
	}
	call("GET", "", "", 401)
	call("POST", "not-a-session", "{", 401)
	call("GET", b.token, "", 200)
	get := func() savingsRow { return api.call("GET", "/play", b.token, nil, 200) }
	initial := get()
	payload := `{"action":"enable","command_id":"` + uuid.NewString() + `","expected_version":"` + businessField[string](t, initial, "version") + `"`
	for _, bad := range []string{payload + `,"action":"disable"}`, payload + `,"extra_days":null}`, payload + `,"goal_id":"` + foreign + `"}`, payload + `,"user_id":"` + a.token + `"}`, payload + `} {}`, payload + `}` + strings.Repeat(" ", 1<<20), strings.Replace(payload, "enable", "save", 1) + `}`, `[]`, `null`, `{}`} {
		call("POST", b.token, bad, 400)
	}
	call("POST", b.token, payload+"}", 200)
	state := get()
	body := savingsBody{"action": "boss", "command_id": uuid.NewString(), "expected_version": businessField[string](t, state, "version"), "goal_id": foreign,
		"expected_financial_version": businessField[string](t, state, "financial_version"), "expected_target_sequence": "0"}
	for _, bad := range []any{nil, 0, "00", "-1", "1.0"} {
		body["expected_target_sequence"] = bad
		api.call("POST", "/play", b.token, body, 400)
	}
	body["expected_target_sequence"] = "0"
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	call("POST", b.token, string(data), 404)
	if !reflect.DeepEqual(state, get()) {
		t.Fatal("invalid command changed settings")
	}
}

func TestPlayOptOutDuringBalanceOverflow(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("overflow")}
	api.settings(api.token, domain.MaxMoney, "END_OF_MONTH", "")
	api.command("reconcile", savingsBody{"amount": 1}, 200)
	goal := api.create("Резерв")
	api.call("POST", "/savings/progress", api.token, savingsBody{
		"command_id": uuid.NewString(), "goal_id": goal, "expected_sequence": "0", "target_kopecks": 1,
	}, 200)
	api.command("allocate", savingsBody{"lines": []savingsBody{{"goal_id": goal, "amount": 1}}}, 200)
	finance := api.state()
	get := func() savingsRow {
		t.Helper()
		return api.call("GET", "/play", api.token, nil, 200)
	}
	command := func(action string) savingsBody {
		t.Helper()
		c := savingsBody{"command_id": uuid.NewString(), "expected_version": businessField[string](t, get(), "version"), "action": action}
		switch action {
		case "save", "boss", "runway":
			c["goal_id"], c["expected_financial_version"] = goal, businessField[string](t, finance, "version")
			if action == "runway" {
				c["extra_days"] = 1
			} else {
				c["expected_target_sequence"] = "1"
			}
			if action == "save" {
				c["deadline"] = "2026-07-31"
			}
		}
		return c
	}
	for _, action := range []string{"enable", "boss", "save"} {
		api.call("POST", "/play", api.token, command(action), 200)
	}
	start := command("runway")
	receipt := api.call("POST", "/play", api.token, start, 200)
	before := get()
	if len(businessField[[]savingsRow](t, before, "badges")) == 0 {
		t.Fatal("expected a visible badge before overflow")
	}

	*api.now = api.now.Add(48 * time.Hour)
	savingsError(t, api.call("GET", "/savings/state", api.token, nil, 409), "CALCULATION_OVERFLOW")
	view := get()
	if string(view["finance_unavailable"]) != "true" || string(view["financial_version"]) != `""` ||
		string(view["version"]) != string(before["version"]) || string(view["badges"]) != "[]" ||
		string(view["enabled"]) != "true" || businessField[string](t, view, "boss_goal_id") != goal {
		t.Fatal("missing settings or misleading metrics during overflow")
	}
	rows := businessField[[]savingsRow](t, view, "challenges")
	if len(rows) != 2 {
		t.Fatal("both opt-outs must remain available")
	}
	for _, row := range rows {
		if len(row) != 2 || row["kind"] == nil || businessField[string](t, row, "goal_id") != goal {
			t.Fatal("expected only challenge identity")
		}
	}
	if !reflect.DeepEqual(receipt, api.call("POST", "/play", api.token, start, 200)) {
		t.Fatal("replay lost its receipt")
	}
	for _, action := range []string{"stop_boss", "stop_save", "stop_runway"} {
		api.call("POST", "/play", api.token, command(action), 200)
	}
	for _, action := range []string{"boss", "save", "runway"} {
		savingsError(t, api.call("POST", "/play", api.token, command(action), 409), "CALCULATION_OVERFLOW")
	}
	api.call("POST", "/play", api.token, command("disable"), 200)
	after := get()
	if string(after["enabled"]) != "false" || string(after["boss_goal_id"]) != "null" || string(after["challenges"]) != "[]" {
		t.Fatal("could not clear settings during overflow")
	}
	*api.now = api.now.Add(-48 * time.Hour)
	if !reflect.DeepEqual(finance, api.state()) {
		t.Fatal("play opt-outs changed finances")
	}
}
