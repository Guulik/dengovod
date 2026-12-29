package httptransport_test

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

const independentPlanPath = "/savings/plan"

func independentPlanCommand(goal, sequence string, monthly, deadline any) opBody {
	return opBody{"command_id": uuid.NewString(), "goal_id": goal, "expected_sequence": sequence, "monthly_kopecks": monthly, "deadline": deadline}
}

func (q *opQA) planResponse(method, path string, body opBody, status int) opJSON {
	q.t.Helper()
	w := q.request(method, independentPlanPath+path, body)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		q.t.Fatalf("%s /savings/plan: got HTTP %d cache %q, want %d no-store", method, w.Code, w.Header().Get("Cache-Control"), status)
	}
	var out opJSON
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		q.t.Fatal(err)
	}
	return out
}

func (q *opQA) readSavingsPlan(id string) opJSON {
	q.t.Helper()
	out := q.planResponse("GET", "?goal_id="+id, nil, 200)
	playFields(q.t, out, opBody{"goal_id": id, "version": businessField[string](q.t, q.goalState(), "version")})
	return out
}

func (q *opQA) savePlan(cmd opBody, seq string) {
	q.t.Helper()
	receipt := q.planResponse("POST", "", cmd, 200)
	playFields(q.t, receipt, opBody{"command_id": cmd["command_id"], "sequence": seq})
}

func checkGuide(t *testing.T, plan opJSON, field, start string, dates int, remaining string, monthly any, status string) {
	t.Helper()
	playFields(t, businessField[opJSON](t, plan, field), opBody{"start_date": start, "contributions": dates, "remaining_kopecks": remaining, "monthly_kopecks": monthly, "status": status})
}

func TestGoalSavingsPlanIndependentVacation(t *testing.T) {
	const created, today, deadline = "2027-01-01", "2027-04-01", "2027-07-01"
	q := newOpQA(t, created)
	q.setup(40_000_000, created+"T09:00:00Z", 0, deadline)
	id := q.newGoal("Отпуск")
	initial := q.readSavingsPlan(id)
	playFields(t, initial, opBody{"sequence": "0", "target_sequence": "0", "deadline": nil, "monthly_kopecks": nil, "target_kopecks": nil, "projections": []any{}, "from_creation": nil, "from_today": nil})
	q.at(today + "T12:00:00Z")
	q.fund(id, 12_000_000)
	q.savePlan(independentPlanCommand(id, "0", nil, deadline), "1")
	playFields(t, q.readSavingsPlan(id), opBody{"from_today": nil, "from_creation": nil, "deadline": deadline})
	version := businessField[string](t, q.goalState(), "version")
	q.call("POST", progressPath, targetRequest(id, "0", 30_000_000), 200)
	first := q.readSavingsPlan(id)
	playFields(t, first, opBody{"sequence": "1", "target_sequence": "1", "version": version, "today": today, "created_date": created, "balance_kopecks": "12000000", "projections": []any{}})
	checkGuide(t, first, "from_creation", created, 6, "30000000", "5000000", "monthly")
	checkGuide(t, first, "from_today", today, 3, "18000000", "6000000", "monthly")
	q.call("POST", progressPath, targetRequest(id, "1", 36_000_000), 200)
	next := q.readSavingsPlan(id)
	playFields(t, next, opBody{"sequence": "1", "target_sequence": "2", "target_kopecks": "36000000", "version": version})
	checkGuide(t, next, "from_creation", created, 6, "36000000", "6000000", "monthly")
	checkGuide(t, next, "from_today", today, 3, "24000000", "8000000", "monthly")
	q.call("POST", progressPath, targetRequest(id, "2", nil), 200)
	playFields(t, q.readSavingsPlan(id), opBody{"version": version, "target_sequence": "3", "target_kopecks": nil, "deadline": deadline, "from_today": nil, "from_creation": nil})
}

func checkSavingsProjections(t *testing.T, plan opJSON, six, twelve, twentyFour string) {
	t.Helper()
	rows := businessField[[]opJSON](t, plan, "projections")
	if len(rows) != 3 {
		t.Fatalf("expected three projections, got %d", len(rows))
	}
	for i, amount := range []string{six, twelve, twentyFour} {
		playFields(t, rows[i], opBody{"months": []int{6, 12, 24}[i], "amount_kopecks": amount})
	}
}

func TestGoalSavingsPlanIndependentNoSideEffects(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(10_000_000, goalDay+"T09:00:00Z", 10_000, goalNext)
	id := q.newGoal("Подушка")
	q.fund(id, 2_000_000)
	q.call("POST", progressPath, targetRequest(id, "0", 25_000_000), 200)
	q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 1_000_000, id), nil)))
	q.activeGoal(id, 2_000_000, 1_000_000)
	q.capital(8_000_000, 2_000_000, 10_000_000)
	playFields(t, q.game(), opBody{"enabled": false})
	snapshot := func() map[string]opJSON {
		t.Helper()
		out := map[string]opJSON{}
		for _, path := range []string{"/balance", "/savings/state", progressPath, "/forecast", "/calendar?from=" + goalDay + "&to=2026-10-10", "/play"} {
			out[path] = q.call("GET", path, nil, 200)
		}
		out["cushion"] = q.call("POST", "/calculators/cushion/calendar", opBody{"goal_id": id, "target_days": 90}, 200)
		return out
	}
	assertUnchanged := func(before map[string]opJSON, counts opCounts) {
		t.Helper()
		q.unchanged(counts)
		for path, after := range snapshot() {
			if !reflect.DeepEqual(before[path], after) {
				t.Fatalf("saving a monthly contribution affected %s", path)
			}
		}
	}
	before, counts := snapshot(), q.counts()
	q.savePlan(independentPlanCommand(id, "0", 5_000_000, "2026-10-10"), "1")
	q.reopen()
	plan := q.readSavingsPlan(id)
	checkSavingsProjections(t, plan, "32000000", "62000000", "122000000")
	checkGuide(t, plan, "from_today", goalDay, 3, "23000000", "7666667", "monthly")
	assertUnchanged(before, counts)

	// A projected amount above the target must not earn a badge or win a challenge.
	q.gameAction("enable", nil)
	q.gameAction("save", opBody{"goal_id": id, "expected_target_sequence": "1", "deadline": goalNext})
	q.gameAction("runway", opBody{"goal_id": id, "extra_days": 1})
	playFields(t, q.game(), opBody{"badges": []any{}})
	before, counts = snapshot(), q.counts()
	q.savePlan(independentPlanCommand(id, "1", domain.MaxMoney, nil), "2")
	playFields(t, q.readSavingsPlan(id), opBody{"from_today": nil, "from_creation": nil})
	assertUnchanged(before, counts)
	q.savePlan(independentPlanCommand(id, "2", 5_000_000, "2026-10-10"), "3")
	q.at(goalPaid)
	q.send("confirm", goalPayment(q.one(goalDay, "PLANNED", 1_000_000), id, false))
	paid := q.readSavingsPlan(id)
	checkSavingsProjections(t, paid, "31000000", "61000000", "121000000")
	checkGuide(t, paid, "from_today", goalDay, 3, "24000000", "8000000", "monthly")
	q.send("unconfirm", awareGoalCommand(q.one(goalDay, "CONFIRMED", 1_000_000).command()))
	checkSavingsProjections(t, q.readSavingsPlan(id), "32000000", "62000000", "122000000")
}

func TestGoalSavingsPlanIndependentShortMonths(t *testing.T) {
	q := newOpQA(t, "2028-01-30")
	q.at("2028-01-30T21:30:00Z")
	id := q.newGoal("Зима")
	q.at("2028-02-15T09:00:00Z")
	q.goalCommand("rename", opBody{"goal_id": id, "name": "Весна"}, 200)
	q.call("POST", progressPath, targetRequest(id, "0", 2_000_000), 200)
	// February must not permanently shift the Jan 31 schedule to the 29th.
	for i, tc := range []struct {
		deadline string
		dates    int
		monthly  any
		status   string
	}{
		{"2028-02-28", 0, nil, "lump_sum"},
		{"2028-02-29", 1, "2000000", "monthly"},
		{"2028-03-30", 1, "2000000", "monthly"},
		{"2028-03-31", 2, "1000000", "monthly"},
		{"2028-04-30", 3, "666667", "monthly"},
	} {
		q.savePlan(independentPlanCommand(id, strconv.Itoa(i), nil, tc.deadline), strconv.Itoa(i+1))
		plan := q.readSavingsPlan(id)
		playFields(t, plan, opBody{"created_date": "2028-01-31", "today": "2028-02-15", "deadline": tc.deadline})
		checkGuide(t, plan, "from_creation", "2028-01-31", tc.dates, "2000000", tc.monthly, tc.status)
	}
}

func TestGoalSavingsPlanIndependentDeadline(t *testing.T) {
	q := newOpQA(t, "2027-05-01")
	q.setup(2_000_000, "2027-05-01T09:00:00Z", 0, "2027-07-02")
	id := q.newGoal("Лето")
	q.at("2027-06-20T10:00:00Z")
	q.fund(id, 400_000)
	q.call("POST", progressPath, targetRequest(id, "0", 1_000_000), 200)
	q.savePlan(independentPlanCommand(id, "0", nil, "2027-07-01"), "1")
	for _, tc := range []struct{ when, today, status string }{
		{"2027-06-30T20:59:59Z", "2027-06-30", "lump_sum"},
		{"2027-06-30T21:00:00Z", "2027-07-01", "due_today"},
		{"2027-07-01T21:00:00Z", "2027-07-02", "overdue"},
	} {
		q.at(tc.when)
		plan := q.readSavingsPlan(id)
		playFields(t, plan, opBody{"today": tc.today, "sequence": "1"})
		checkGuide(t, plan, "from_creation", "2027-05-01", 2, "1000000", "500000", "monthly")
		checkGuide(t, plan, "from_today", tc.today, 0, "600000", nil, tc.status)
	}
	// A past date is editable. Reaching the goal now takes priority over overdue.
	q.savePlan(independentPlanCommand(id, "1", 1, "2027-07-01"), "2")
	q.fund(id, 600_000)
	checkGuide(t, q.readSavingsPlan(id), "from_today", "2027-07-02", 0, "0", "0", "reached")
}

func TestGoalSavingsPlanIndependentSignedLimits(t *testing.T) {
	q := newOpQA(t, "2027-01-31")
	a, b := q.newGoal("Расходы"), q.newGoal("Резерв")
	// No reconciliation or income. Opposite balances sum to zero.
	q.goalCommand("move", opBody{"from_goal_id": a, "to_goal_id": b, "amount": domain.MaxMoney}, 200)
	for _, id := range []string{a, b} {
		q.call("POST", progressPath, targetRequest(id, "0", domain.MaxMoney), 200)
		q.savePlan(independentPlanCommand(id, "0", domain.MaxMoney, "2027-02-28"), "1")
	}
	pos := q.readSavingsPlan(b)
	checkSavingsProjections(t, pos, "63050394783186937", "117093590311632883", "225179981368524775")
	checkGuide(t, pos, "from_today", "2027-01-31", 1, "0", "0", "reached")
	neg := q.readSavingsPlan(a)
	playFields(t, neg, opBody{"balance_kopecks": "-9007199254740991", "monthly_kopecks": "9007199254740991"})
	checkGuide(t, neg, "from_today", "2027-01-31", 1, "18014398509481982", "18014398509481982", "monthly")
	checkGuide(t, neg, "from_creation", "2027-01-31", 1, "9007199254740991", "9007199254740991", "monthly")
	q.goalCommand("move", opBody{"from_goal_id": b, "to_goal_id": a, "amount": domain.MaxMoney - 7_000_000}, 200)
	q.savePlan(independentPlanCommand(a, "1", 1_000_000, "2027-04-30"), "2")
	q.call("POST", progressPath, targetRequest(a, "1", 5_000_000), 200)
	neg = q.readSavingsPlan(a)
	checkSavingsProjections(t, neg, "-1000000", "5000000", "17000000")
	checkGuide(t, neg, "from_today", "2027-01-31", 3, "12000000", "4000000", "monthly")
}

func TestGoalSavingsPlanIndependentLastKopeck(t *testing.T) {
	q := newOpQA(t, "2027-04-01")
	q.setup(10_000, "2027-04-01T09:00:00Z", 0, "2027-07-01")
	id := q.newGoal("Билеты")
	q.call("POST", progressPath, targetRequest(id, "0", 10_000), 200)
	q.savePlan(independentPlanCommand(id, "0", nil, "2027-07-01"), "1")
	checkGuide(t, q.readSavingsPlan(id), "from_today", "2027-04-01", 3, "10000", "3334", "monthly")
	q.call("POST", progressPath, targetRequest(id, "1", 1), 200)
	checkGuide(t, q.readSavingsPlan(id), "from_today", "2027-04-01", 3, "1", "1", "monthly")
	q.call("POST", progressPath, targetRequest(id, "2", 10_000), 200)
	q.at("2027-05-01T10:00:00Z")
	q.fund(id, 3334)
	q.at("2027-06-01T10:00:00Z")
	q.fund(id, 3334)
	checkGuide(t, q.readSavingsPlan(id), "from_today", "2027-06-01", 1, "3332", "3332", "monthly")
}

func TestGoalSavingsPlanIndependentClear(t *testing.T) {
	const day = "2027-01-01"
	q := newOpQA(t, day)
	id, other := q.newGoal("Отпуск"), q.newGoal("Ремонт")
	q.savePlan(independentPlanCommand(other, "0", 800_000, nil), "1")
	q.call("POST", progressPath, targetRequest(id, "0", 1), 200)
	before := q.readSavingsPlan(id)
	cmd := independentPlanCommand(id, "0", 1, day)
	for _, field := range []string{"monthly_kopecks", "deadline"} {
		value := cmd[field]
		delete(cmd, field)
		q.planResponse("POST", "", cmd, 400)
		cmd[field] = value
	}
	cmd["deadline"] = "2026-12-31"
	q.planResponse("POST", "", cmd, 400)
	cmd["deadline"] = day
	if !reflect.DeepEqual(before, q.readSavingsPlan(id)) {
		t.Fatal("invalid settings changed the plan")
	}
	q.savePlan(cmd, "1")
	checkGuide(t, q.readSavingsPlan(id), "from_creation", day, 0, "1", nil, "due_today")
	q.savePlan(independentPlanCommand(id, "1", nil, "9999-12-31"), "2")
	checkGuide(t, q.readSavingsPlan(id), "from_today", day, 95675, "1", "1", "monthly")
	clear := independentPlanCommand(id, "2", nil, nil)
	q.savePlan(clear, "3")
	q.reopen()
	q.savePlan(clear, "3")
	playFields(t, q.readSavingsPlan(id), opBody{"sequence": "3", "target_kopecks": "1", "deadline": nil, "monthly_kopecks": nil, "projections": []any{}, "from_today": nil, "from_creation": nil})
	checkSavingsProjections(t, q.readSavingsPlan(other), "4800000", "9600000", "19200000")
}

func TestGoalSavingsPlanIndependentReplayAndArchive(t *testing.T) {
	q := newOpQA(t, "2027-01-01")
	id := q.newGoal("Отпуск")
	first := independentPlanCommand(id, "0", 5_000_000, "2027-07-01")
	q.savePlan(first, "1")
	q.savePlan(independentPlanCommand(id, "1", 6_000_000, "2027-08-01"), "2")
	q.reopen()
	q.savePlan(first, "1")
	opCode(t, q.planResponse("POST", "", independentPlanCommand(id, "1", 1, nil), 409), "STALE_VERSION")
	q.at("2027-04-01T12:00:00Z")
	q.goalCommand("archive", opBody{"goal_id": id}, 200)
	q.reopen()
	q.savePlan(first, "1")
	first["deadline"] = nil
	opCode(t, q.planResponse("POST", "", first, 409), "COMMAND_ID_REUSED")
	opCode(t, q.planResponse("GET", "?goal_id="+id, nil, 409), "GOAL_ARCHIVED")
	opCode(t, q.planResponse("POST", "", independentPlanCommand(id, "2", nil, nil), 409), "GOAL_ARCHIVED")
	q.goalCommand("restore", opBody{"goal_id": id}, 200)
	active := q.readSavingsPlan(id)
	playFields(t, active, opBody{"sequence": "2", "created_date": "2027-01-01", "today": "2027-04-01", "monthly_kopecks": "6000000", "deadline": "2027-08-01"})
	checkSavingsProjections(t, active, "36000000", "72000000", "144000000")
}

func TestGoalSavingsPlanIndependentIsolation(t *testing.T) {
	q := newOpQA(t, "2027-01-01")
	other := *q
	other.open("other")
	a, b := q.newGoal("Отпуск"), other.newGoal("Отпуск")
	own := independentPlanCommand(a, "0", 5_000_000, "2027-07-01")
	q.savePlan(own, "1")
	anon := *q
	anon.token = ""
	anon.planResponse("GET", "?goal_id="+a, nil, 401)
	anon.planResponse("POST", "", own, 401)
	missing := uuid.NewString()
	foreignGet := other.planResponse("GET", "?goal_id="+a, nil, 404)
	unknownGet := other.planResponse("GET", "?goal_id="+missing, nil, 404)
	foreignPost := other.planResponse("POST", "", own, 404)
	unknownPost := other.planResponse("POST", "", independentPlanCommand(missing, "0", 5_000_000, "2027-07-01"), 404)
	if !reflect.DeepEqual(foreignGet, unknownGet) || !reflect.DeepEqual(foreignPost, unknownPost) {
		t.Fatal("response disclosed another owner's goal")
	}
	second := independentPlanCommand(b, "0", 800_000, nil)
	second["command_id"] = own["command_id"]
	other.savePlan(second, "1")
	playFields(t, other.readSavingsPlan(b), opBody{"monthly_kopecks": "800000", "deadline": nil})
	playFields(t, q.readSavingsPlan(a), opBody{"monthly_kopecks": "5000000", "deadline": "2027-07-01"})
}

// Two sessions change different settings from the same financial snapshot.
// Both edits must survive. A stale plan must not erase the new target.
func TestGoalSavingsPlanIndependentParallelSettings(t *testing.T) {
	q := newOpQA(t, "2027-04-01")
	q.setup(3_000_000, "2027-04-01T09:00:00Z", 0, "2027-07-01")
	id := q.newGoal("Отпуск")
	q.fund(id, 3_000_000)
	q.call("POST", progressPath, targetRequest(id, "0", 9_000_000), 200)
	q.savePlan(independentPlanCommand(id, "0", nil, "2027-07-01"), "1")
	second := *q
	second.open("owner")
	old := second.readSavingsPlan(id)
	checkGuide(t, old, "from_today", "2027-04-01", 3, "6000000", "2000000", "monthly")
	before := q.counts()
	target := targetRequest(id, "1", 12_000_000)
	cmd := independentPlanCommand(id, "1", 800_000, "2027-07-01")
	result := make(chan int, 1)
	go func() { result <- second.request("POST", progressPath, target).Code }()
	saved := q.request("POST", independentPlanPath, cmd)
	if status := <-result; status != 200 || saved.Code != 200 {
		t.Fatalf("target HTTP %d, plan HTTP %d", status, saved.Code)
	}
	opCode(t, second.planResponse("POST", "", independentPlanCommand(id, "1", nil, nil), 409), "STALE_VERSION")
	q.unchanged(before)
	for _, session := range []*opQA{q, &second} {
		plan := session.readSavingsPlan(id)
		playFields(t, plan, opBody{"version": businessField[string](t, old, "version"), "target_sequence": "2", "sequence": "2", "monthly_kopecks": "800000"})
		checkGuide(t, plan, "from_today", "2027-04-01", 3, "9000000", "3000000", "monthly")
		checkSavingsProjections(t, plan, "7800000", "12600000", "22200000")
	}
}

func TestGoalSavingsPlanIndependentMidnight(t *testing.T) {
	const created, deadline = "2027-01-01", "2027-07-01"
	q := newOpQA(t, created)
	q.setup(40_000_000, created+"T09:00:00Z", 0, deadline)
	id := q.newGoal("Отпуск")
	q.at("2027-04-01T20:59:59Z")
	q.fund(id, 12_000_000)
	q.call("POST", progressPath, targetRequest(id, "0", 30_000_000), 200)
	q.savePlan(independentPlanCommand(id, "0", nil, deadline), "1")
	before := q.counts()
	check := func(today string, dates int, amount string) string {
		t.Helper()
		state := q.goalState()
		playFields(t, state, opBody{"financial_date": today, "revision": strconv.FormatInt(before.revision, 10)})
		q.capital(28_000_000, 12_000_000, 40_000_000)
		plan := q.readSavingsPlan(id)
		playFields(t, plan, opBody{"created_date": created, "today": today, "deadline": deadline, "sequence": "1", "target_sequence": "1", "balance_kopecks": "12000000", "target_kopecks": "30000000"})
		checkGuide(t, plan, "from_creation", created, 6, "30000000", "5000000", "monthly")
		checkGuide(t, plan, "from_today", today, dates, "18000000", amount, "monthly")
		q.unchanged(before)
		return businessField[string](t, plan, "version")
	}
	first := check("2027-04-01", 3, "6000000")
	q.at("2027-04-01T21:00:00Z")
	// The snapshot includes the Moscow date even when the ledger did not change.
	if second := check("2027-04-02", 2, "9000000"); second == first {
		t.Fatal("snapshot version did not change at Moscow midnight")
	}
}
