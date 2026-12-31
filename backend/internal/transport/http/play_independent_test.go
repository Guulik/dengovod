package httptransport_test

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

func playReply(t *testing.T, w *httptest.ResponseRecorder, status int) opJSON {
	t.Helper()
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("play HTTP %d, expected %d with no-store", w.Code, status)
	}
	var out opJSON
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (q *opQA) game() opJSON {
	q.t.Helper()
	return playReply(q.t, q.request("GET", "/play", nil), 200)
}

func (q *opQA) playRequest(action string, args opBody) opBody {
	q.t.Helper()
	state := q.game()
	cmd := opBody{"command_id": uuid.NewString(), "expected_version": businessField[string](q.t, state, "version"), "action": action}
	if args["goal_id"] != nil {
		cmd["expected_financial_version"] = businessField[string](q.t, state, "financial_version")
	}
	for k, v := range args {
		cmd[k] = v
	}
	return cmd
}

func (q *opQA) playPost(cmd opBody, status int) opJSON {
	q.t.Helper()
	return playReply(q.t, q.request("POST", "/play", cmd), status)
}

func (q *opQA) gameAction(action string, args opBody) {
	q.t.Helper()
	q.playPost(q.playRequest(action, args), 200)
}

func playFields(t *testing.T, row opJSON, fields opBody) {
	t.Helper()
	for k, v := range fields {
		want, err := json.Marshal(v)
		if err != nil || string(row[k]) != string(want) {
			t.Fatalf("play %s got %s, want %s", k, row[k], want)
		}
	}
}

func (q *opQA) challenge(kind string, want opBody) {
	q.t.Helper()
	for _, c := range businessField[[]opJSON](q.t, q.game(), "challenges") {
		if businessField[string](q.t, c, "kind") == kind {
			playFields(q.t, c, want)
			return
		}
	}
	q.t.Fatalf("no %s challenge", kind)
}

func TestPlayIndependentCollection(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(10_000, "2026-07-10T10:00:00Z", 0, goalNext)
	var goals []string
	for _, name := range []string{"А", "Б", "В", "Г", "Д"} {
		goals = append(goals, q.newGoal(name))
	}
	a, b := goals[0], goals[1]
	q.fund(a, 24) // No target yet. Both target writes below share a financial revision.
	q.call("POST", progressPath, targetRequest(a, "0", 100), 200)
	q.call("POST", progressPath, targetRequest(a, "1", 101), 200)
	for _, id := range goals[1:] {
		q.call("POST", progressPath, targetRequest(id, "0", 100), 200)
	}
	q.fund(a, 1)
	playFields(t, q.game(), opBody{"enabled": false, "badges": []any{}})
	q.gameAction("enable", nil)
	playFields(t, q.game(), opBody{"badges": []any{}})
	q.at("2026-07-10T20:59:59Z")
	q.fund(a, 1)
	// 26/101 crosses a quarter. A move across 50% and a return give no awards.
	q.goalCommand("move", opBody{"from_goal_id": b, "to_goal_id": a, "amount": 25}, 200)
	q.goalCommand("return", opBody{"goal_id": a, "amount": 25}, 200)
	q.goalCommand("move", opBody{"from_goal_id": a, "to_goal_id": b, "amount": 25}, 200)
	q.at("2026-07-10T21:00:00Z")
	q.fund(a, 100)
	q.fund(b, 100)
	q.fund(goals[2], 100)
	// The final two cross in reverse creation order.
	batch := opBody{"lines": []opBody{{"goal_id": goals[4], "amount": 100}, {"goal_id": goals[3], "amount": 100}}}
	receipt := q.goalCommand("allocate", batch, 200)
	q.goalCommand("return", opBody{"goal_id": a, "amount": 101}, 200)
	q.goalCommand("archive", opBody{"goal_id": a}, 200)
	q.goalCommand("restore", opBody{"goal_id": a}, 200)
	q.call("POST", progressPath, targetRequest(a, "2", 20), 200)
	q.fund(a, 20)
	q.gameAction("disable", nil)
	playFields(t, q.game(), opBody{"badges": []any{}})
	q.at("2026-07-12T09:00:00Z")
	q.reopen()
	if !reflect.DeepEqual(receipt, q.call("POST", "/savings/allocate", batch, 200)) {
		t.Fatal("lost original allocation receipt")
	}
	q.gameAction("enable", nil)
	type award struct{ goal, kind string }
	want := map[award]string{{a, "first"}: goalNext, {goals[3], "five"}: goalNext}
	for _, id := range goals {
		for _, kind := range []string{"quarter", "half", "complete"} {
			want[award{id, kind}] = goalNext
		}
	}
	want[award{a, "quarter"}] = goalDay
	for _, badge := range businessField[[]opJSON](t, q.game(), "badges") {
		key := award{businessField[string](t, badge, "goal_id"), businessField[string](t, badge, "kind")}
		when := businessField[time.Time](t, badge, "earned_at")
		if want[key] != when.In(time.FixedZone("MSK", 3*3600)).Format(time.DateOnly) {
			t.Fatalf("duplicate, unexpected or misdated award %v", key)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatalf("missing awards: %v", want)
	}
}

func TestPlayIndependentBossAndDeadline(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(5_000, "2026-07-10T09:00:00Z", 10, goalNext)
	id := q.newGoal("Отпуск")
	q.fund(id, 750)
	q.call("POST", progressPath, targetRequest(id, "0", 1000), 200)
	boss := opBody{"goal_id": id, "expected_target_sequence": "1"}
	before := q.counts()
	state := q.goalState()
	q.playPost(q.playRequest("boss", boss), 409)
	q.gameAction("enable", nil)
	q.gameAction("boss", boss)
	q.gameAction("save", opBody{"goal_id": id, "expected_target_sequence": "1", "deadline": goalNext})
	q.unchanged(before)
	if !reflect.DeepEqual(state, q.goalState()) {
		t.Fatal("play changed financial state")
	}
	q.checkProgress(id, "1", "1000", "250", 75, false)
	stale := q.playRequest("boss", boss)
	q.call("POST", progressPath, targetRequest(id, "1", 750), 200)
	opCode(t, q.playPost(stale, 409), "STALE_VERSION")
	q.checkProgress(id, "2", "750", "0", 100, true)
	playFields(t, q.game(), opBody{"boss_goal_id": id, "badges": []any{}})
	q.at(goalPaid)
	fact := opFact(goalPaid, false)
	fact["goal_id"] = id
	q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 100, id), fact)))
	q.checkProgress(id, "2", "750", "100", 86, false)
	q.send("unconfirm", awareGoalCommand(q.one(goalDay, "CONFIRMED", 100).command()))
	playFields(t, q.game(), opBody{"badges": []any{}})
	q.at("2026-07-11T20:59:59Z")
	q.challenge("save", opBody{"target_kopecks": "1000", "deadline": goalNext, "status": "active"})
	q.fund(id, 250)
	q.challenge("save", opBody{"status": "success"})
	q.at("2026-07-11T21:00:00Z")
	q.challenge("save", opBody{"status": "expired"})
}

func TestPlayIndependentRunway(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(100_000, "2026-07-10T09:00:00Z", 100, goalNext)
	a, b := q.newGoal("Подушка"), q.newGoal("Соседняя")
	q.fund(a, 1000)
	q.gameAction("enable", nil)
	start := opBody{"goal_id": a, "extra_days": 3}
	stale := q.playRequest("runway", start)
	q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 700, b), nil)))
	opCode(t, q.playPost(stale, 409), "STALE_VERSION")
	q.gameAction("runway", start)
	q.fund(a, 300)
	q.challenge("runway", opBody{"initial_days": 10, "current_days": 13, "status": "success"})
	q.send("create", awareGoalCommand(opCreate(goalExpense(goalNext, 100, a), nil)))
	q.challenge("runway", opBody{"current_days": 12, "status": "active"})
	q.send("cancel", awareGoalCommand(q.one(goalNext, "PLANNED", 100).command()))
	q.goalCommand("move", opBody{"from_goal_id": a, "to_goal_id": b, "amount": 1301}, 200)
	q.challenge("runway", opBody{"current_days": nil, "status": "unavailable"})
	q.gameAction("stop_runway", nil)
	q.fund(a, 36_001)
	q.gameAction("runway", opBody{"goal_id": a, "extra_days": 5})
	q.fund(a, 600)
	q.challenge("runway", opBody{"initial_days": 360, "current_days": 366, "status": "success"})
	q.gameAction("stop_runway", nil)
	q.playPost(q.playRequest("runway", start), 409)
}

func TestPlayIndependentReloadDuringRead(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(5000, "2026-07-10T09:00:00Z", 100, goalNext)
	id := q.newGoal("Резерв")
	q.call("POST", progressPath, targetRequest(id, "0", 1000), 200)
	q.fund(id, 250)
	file := filepath.Join(t.TempDir(), "rules.yaml")
	replace := func(doc string) {
		t.Helper()
		if err := os.WriteFile(file+".new", []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file+".new", file); err != nil {
			t.Fatal(err)
		}
	}
	source := rules.New(file)
	app := service.New(q.store, service.WithRules(source))
	app.Now = func() time.Time { return q.now }
	q.router = httptransport.NewRouter(app)
	before := q.counts()
	q.playPost(q.playRequest("enable", nil), 409)
	replace("achievements: true\nboss: false\nchallenges: true\n")
	q.gameAction("enable", nil)
	q.gameAction("save", opBody{"goal_id": id, "expected_target_sequence": "1", "deadline": goalDay})
	boss := opBody{"goal_id": id, "expected_target_sequence": "1"}
	q.playPost(q.playRequest("boss", boss), 409)

	// Pause one request after taking the policy snapshot, before evaluating rewards.
	pending := *q
	entered, release := make(chan struct{}), make(chan struct{})
	gated := service.New(q.store, service.WithRules(source))
	gated.Now = func() time.Time { close(entered); <-release; return q.now }
	pending.router = httptransport.NewRouter(gated)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- pending.request("GET", "/play", nil) }()
	select {
	case <-entered:
	case <-done:
		t.Fatal("play request never sampled its clock")
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("play request did not reach its snapshot")
	}
	func() {
		defer close(release)
		replace("achievements: false\nboss: true\nchallenges: false\n")
		if source.Snapshot() != (rules.Flags{Boss: true}) {
			t.Fatal("replacement was not applied")
		}
	}()
	old := playReply(t, <-done, 200)
	playFields(t, businessField[opJSON](t, old, "available"), opBody{"achievements": true, "boss": false, "challenges": true})
	if len(businessField[[]opJSON](t, old, "badges")) != 1 {
		t.Fatal("in-flight request lost its award")
	}
	playFields(t, businessField[[]opJSON](t, old, "challenges")[0], opBody{"status": "active", "target_kopecks": "1000"})
	replace("achievements: true\nboss: false\nchallenges: 'true'\n")
	now := q.game()
	playFields(t, businessField[opJSON](t, now, "available"), opBody{"achievements": false, "boss": true, "challenges": false})
	playFields(t, now, opBody{"badges": []any{}, "challenges": []opBody{{"goal_id": id, "kind": "save"}}})
	q.gameAction("boss", boss)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	q.playPost(q.playRequest("runway", opBody{"goal_id": id, "extra_days": 1}), 409)
	replace("achievements: false\nboss: false\nchallenges: false\n")
	q.gameAction("stop_boss", nil)
	q.gameAction("stop_save", nil)
	q.gameAction("disable", nil)
	q.checkProgress(id, "1", "1000", "750", 25, false)
	q.call("POST", "/calculators/cushion/calendar", opBody{"goal_id": id}, 200)
	q.call("POST", "/calculators/cushion", opBody{"reserve_kopecks": 250, "expenses_30d_kopecks": 100}, 200)
	q.unchanged(before)
}

func TestPlayIndependentConcurrentStartAndIsolation(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(1000, "2026-07-10T09:00:00Z", 100, goalNext)
	id := q.newGoal("Резерв")
	q.call("POST", progressPath, targetRequest(id, "0", 800), 200)
	q.fund(id, 500)
	q.gameAction("enable", nil)
	device := *q
	device.open("owner")
	other := *q
	other.open("other")
	other.newGoal("Резерв")
	other.gameAction("enable", nil)
	before := q.counts()
	start := opBody{"goal_id": id, "expected_target_sequence": "1", "deadline": goalDay}
	requests := []opBody{q.playRequest("save", start), device.playRequest("save", start)}
	results := make(chan *httptest.ResponseRecorder, 2)
	for i, client := range []*opQA{q, &device} {
		go func() { results <- client.request("POST", "/play", requests[i]) }()
	}
	win, lose := <-results, <-results
	if win.Code != 200 {
		win, lose = lose, win
	}
	playReply(t, win, 200)
	opCode(t, playReply(t, lose, 409), "STALE_VERSION")
	q.gameAction("runway", opBody{"goal_id": id, "extra_days": 1})
	q.gameAction("disable", nil)
	hidden := q.game()
	playFields(t, hidden, opBody{"enabled": false, "badges": []any{}})
	rows := businessField[[]opJSON](t, hidden, "challenges")
	if len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 2 {
		t.Fatal("hidden game leaked metrics or lost active challenges")
	}
	q.gameAction("enable", nil)
	q.challenge("save", opBody{"deadline": goalDay, "status": "active"})
	q.challenge("runway", opBody{"initial_days": 5, "current_days": 5})
	stop := q.playRequest("stop_save", nil)
	receipt := q.playPost(stop, 200)
	start["deadline"] = goalNext
	q.gameAction("save", start)
	q.reopen()
	if !reflect.DeepEqual(receipt, q.playPost(stop, 200)) {
		t.Fatal("stop replay lost receipt")
	}
	q.challenge("save", opBody{"deadline": goalNext})
	q.challenge("runway", opBody{"initial_days": 5})
	foreign := other.playPost(other.playRequest("save", start), 404)
	start["goal_id"] = uuid.NewString()
	if !reflect.DeepEqual(foreign, other.playPost(other.playRequest("save", start), 404)) {
		t.Fatal("foreign goal existence leaked")
	}
	playFields(t, other.game(), opBody{"badges": []any{}, "challenges": []any{}, "boss_goal_id": nil})
	anon := *q
	anon.token = ""
	playReply(t, anon.request("GET", "/play", nil), 401)
	anon.playPost(stop, 401)
	q.unchanged(before)
}

// Settings and money have independent versions. Either write may commit first.
// At a shared timestamp only the revision recorded by the target identifies
// which target was effective for the allocation.
func TestPlayIndependentConcurrentTarget(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(1_000, "2026-07-10T09:00:00Z", 0, goalNext)
	id := q.newGoal("Резерв")
	q.gameAction("enable", nil)
	q.call("POST", progressPath, targetRequest(id, "0", 100), 200)
	second := *q
	second.open("owner")
	rev := businessField[string](t, q.goalState(), "version")
	allocate := opBody{"command_id": uuid.NewString(), "expected_version": rev, "lines": []opBody{{"goal_id": id, "amount": 25}}}
	target := targetRequest(id, "1", 200)
	start := make(chan struct{})
	writes := make(chan int, 2)
	go func() { <-start; writes <- q.request("POST", "/savings/allocate", allocate).Code }()
	go func() { <-start; writes <- second.request("POST", progressPath, target).Code }()
	close(start)
	if a, b := <-writes, <-writes; a != 200 || b != 200 {
		t.Fatalf("expected two independent writes, got %d and %d", a, b)
	}
	db, err := sql.Open("sqlite", "file:"+q.file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var targetRev, depositRev int64
	err = db.QueryRowContext(t.Context(), `SELECT t.financial_revision,c.committed_version
        FROM goal_targets t JOIN savings_commands c ON t.user_id=c.user_id
        WHERE t.command_id=? AND c.command_id=?`, target["command_id"], allocate["command_id"]).Scan(&targetRev, &depositRev)
	if err != nil {
		t.Fatal(err)
	}
	if targetRev > depositRev {
		t.Fatal("target references an unrelated financial revision")
	}
	q.capital(975, 25, 1000)
	// A late purchase changes the historical balance, not the allocation's receipt.
	fact := opFact("2026-07-09T10:00:00Z", false)
	fact["goal_id"] = id
	q.send("create", awareGoalCommand(opCreate(goalExpense("2026-07-09", 10, id), fact)))
	q.call("POST", progressPath, targetRequest(id, "2", nil), 200)
	q.reopen()
	q.capital(975, 15, 990)
	badges := businessField[[]opJSON](t, q.game(), "badges")
	if targetRev == depositRev {
		// Deposit came first at target 100.
		if len(badges) != 1 {
			t.Fatalf("expected only a quarter, got %d badges", len(badges))
		}
		playFields(t, badges[0], opBody{"kind": "quarter", "goal_id": id, "earned_at": "2026-07-10T15:00:00+03:00"})
	} else if len(badges) != 0 {
		t.Fatal("25 of 200 must not earn a quarter")
	}
}
