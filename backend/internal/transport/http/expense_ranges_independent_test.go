package httptransport_test

import (
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

const (
	rangeStart = "2026-07-28"
	rangeMid   = "2026-07-30"
	rangeEnd   = "2026-07-31"
	rangeAfter = "2026-08-01"
)

func warcraftPlan(goal any) opBody {
	p := goalExpense(rangeStart, 180_000, goal)
	p["date_to"], p["amount_min"], p["comment"] = rangeEnd, opMoney(130_000), "Warcraft"
	return p
}

func rangePayment(row opEntry, when string, price int64, goal any, marked bool) opBody {
	cmd := awareGoalCommand(row.command())
	fact := opFact(when, marked)
	fact["goal_id"], fact["amount"] = goal, opMoney(price)
	cmd["fact"] = fact
	return cmd
}

// Each key must occupy exactly one slot in the entire response. Compare both
// representations, including the version used by a client acting mid-period.
func (q *opQA) rangeWindow(from, to string, want map[string]string) map[string]opJSON {
	t := q.t
	t.Helper()
	var full map[string]opJSON
	for _, view := range []string{"", "&view=operations"} {
		out := q.call("GET", "/calendar?from="+from+"&to="+to+view, nil, 200)
		version := businessField[string](t, out, "version")
		found := map[string]opJSON{}
		add := func(slot string, rows []opJSON) {
			t.Helper()
			for _, row := range rows {
				id := businessField[string](t, row, "operation_id")
				if found[id] != nil || want[id] != slot || version == "" || businessField[string](t, row, "version") != version {
					t.Fatalf("%s..%s%s: unexpected key, slot or version at %s for %s, expected %v", from, to, view, slot, id, want)
				}
				found[id] = row
			}
		}
		if _, ok := out["ongoing_ranges"]; ok {
			ongoing := businessField[[]opJSON](t, out, "ongoing_ranges")
			for _, row := range ongoing {
				playFields(t, row, opBody{"status": "PLANNED", "plan_available": true})
			}
			add("ongoing", ongoing)
		}
		for _, day := range businessField[[]opJSON](t, out, "days") {
			add(businessField[string](t, day, "date"), businessField[[]opJSON](t, day, "events"))
		}
		if len(found) != len(want) || full != nil && !reflect.DeepEqual(full, found) {
			t.Fatalf("%s..%s%s: got %d entries, want %v, calendars must match", from, to, view, len(found), want)
		}
		full = found
	}
	return full
}

func warcraftBounds(t *testing.T, row opJSON, id string, price int64) {
	t.Helper()
	playFields(t, row, opBody{"operation_id": id, "scheduled_date": rangeStart, "date_to": rangeEnd, "comment": "Warcraft"})
	businessMoney(t, row, "amount_min", 130_000)
	businessMoney(t, row, "amount", price)
	if string(row["status"]) == `"CONFIRMED"` {
		businessMoney(t, row, "planned_amount", 180_000)
	} else if _, ok := row["planned_amount"]; ok {
		t.Fatal("unexpected fact maximum on a plan")
	}
}

func (q *opQA) rangeCushion(source opBody, want opBody) opJSON {
	q.t.Helper()
	source["target_days"] = 2
	out := q.call("POST", "/calculators/cushion/calendar", source, 200)
	base := businessField[opJSON](q.t, out, "base")
	playFields(q.t, base, want)
	return base
}

func TestExpenseRangesIndependentWarcraft(t *testing.T) {
	q := newOpQA(t, "2026-07-27")
	q.setup(1_000_000, "2026-07-27T09:00:00Z", 0, rangeEnd)
	id := q.send("create", awareGoalCommand(opCreate(warcraftPlan(nil), nil))).ID
	q.evening("2026-07-27", 0, 1_000_000)
	q.evening(rangeStart, 1, 820_000)
	q.evening(rangeEnd, 0, 820_000)
	q.at(rangeMid + "T12:00:00Z")
	q.totals(1_000_000, 820_000)
	businessMoney(t, q.call("GET", "/forecast", nil, 200), "required_remaining", 180_000)
	q.evening(rangeMid, 0, 820_000)
	row := q.rangeWindow(rangeMid, rangeEnd, map[string]string{id: "ongoing"})[id]
	warcraftBounds(t, row, id, 180_000)
	base := q.rangeCushion(opBody{"reserve_kopecks": 150_000}, opBody{
		"full_days": 0, "shortfall_date": rangeMid, "deficit_kopecks": "30000", "target_kopecks": "180000",
	})
	payments := businessField[[]opJSON](t, base, "payments")
	if len(payments) != 1 {
		t.Fatal("expected just one payment causing the shortfall")
	}
	playFields(t, payments[0], opBody{"name": "Warcraft", "amount_kopecks": "180000"})

	// A late charge below the estimate, including a corrected retry with the original key.
	q.at(rangeAfter + "T12:00:00Z")
	q.totals(1_000_000, 1_000_000)
	plan := q.one(rangeStart, "PLANNED", 180_000)
	before := q.counts()
	pay := rangePayment(plan, rangeAfter+"T11:00:00Z", 120_000, nil, false)
	fact := pay["fact"].(opBody)
	delete(fact, "amount")
	q.reject("confirm", pay, 400)
	fact["amount"] = opMoney(0)
	q.reject("confirm", pay, 400)
	fact["amount"] = opMoney(120_000)
	fact["effective_at"] = rangeAfter + "T13:00:00Z"
	q.reject("confirm", pay, 400)
	q.unchanged(before)
	fact["effective_at"] = rangeAfter + "T11:00:00Z"
	r := q.send("confirm", pay)
	before = q.counts()
	opCode(t, q.reject("confirm", rangePayment(plan, rangeAfter+"T11:00:00Z", 160_000, nil, false), 409), "STALE_VERSION")
	q.reopen()
	q.repeat("confirm", pay, r)
	fact["amount"] = opMoney(120_001)
	opCode(t, q.reject("confirm", pay, 409), "COMMAND_ID_REUSED")
	q.unchanged(before)
	q.totals(880_000, 880_000)
	paid := q.rangeWindow(rangeMid, rangeAfter, map[string]string{id: rangeAfter})[id]
	playFields(t, paid, opBody{"status": "CONFIRMED"})
	warcraftBounds(t, paid, id, 120_000)
	q.day(rangeStart, 0)
	if !q.send("unconfirm", awareGoalCommand(q.one(rangeAfter, "CONFIRMED", 120_000).command())).Restored {
		t.Fatal("no restored plan")
	}
	q.totals(1_000_000, 1_000_000)
	restored := q.rangeWindow(rangeStart, rangeAfter, map[string]string{id: rangeStart})[id]
	playFields(t, restored, opBody{"status": "PLANNED"})
	warcraftBounds(t, restored, id, 180_000)
}

func TestExpenseRangesIndependentMonthAndHorizon(t *testing.T) {
	q := newOpQA(t, "2026-07-29")
	q.setup(1_000_000, "2026-07-29T09:00:00Z", 0, "2026-08-03")
	p := warcraftPlan(nil)
	p["date"], p["date_to"] = rangeMid, "2026-08-02"
	required := q.send("create", awareGoalCommand(opCreate(p, nil))).ID
	q.at("2026-07-31T21:00:00Z") // Moscow midnight, August 1.
	q.evening(rangeAfter, 0, 820_000)
	row := q.rangeWindow(rangeAfter, "2026-08-31", map[string]string{required: "ongoing"})[required]
	playFields(t, row, opBody{"scheduled_date": rangeMid, "date_to": "2026-08-02"})
	p["date"], p["date_to"], p["necessity"] = rangeAfter, "2026-08-03", "OPTIONAL"
	optional := q.send("create", awareGoalCommand(opCreate(p, nil))).ID
	q.rangeWindow(rangeAfter, "2026-08-31", map[string]string{required: "ongoing", optional: rangeAfter})
	q.at("2026-08-02T20:59:59Z")
	q.rangeWindow("2026-08-02", "2026-08-03", map[string]string{required: "ongoing", optional: "ongoing"})
	q.totals(1_000_000, 820_000)
	q.evening("2026-08-02", 0, 640_000)
	businessMoney(t, q.call("GET", "/forecast", nil, 200), "optional_remaining", 180_000)
	q.rangeCushion(opBody{"reserve_kopecks": 150_000}, opBody{"target_kopecks": "180000", "full_days": 0})
	q.at("2026-08-02T21:00:00Z")
	q.rangeWindow("2026-08-03", "2026-08-03", map[string]string{optional: "ongoing"})
	q.evening("2026-08-03", 0, 820_000)
	q.totals(1_000_000, 1_000_000)
	q.rangeCushion(opBody{"reserve_kopecks": 150_000}, opBody{"target_kopecks": "0", "no_expenses": true})
}

func TestExpenseRangesIndependentGoal(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(1_300_000, rangeMid+"T09:00:00Z", 10_000, rangeEnd)
	a := q.newGoal("Подушка")
	q.fund(a, 300_000)
	id := q.send("create", awareGoalCommand(opCreate(warcraftPlan(a), nil))).ID
	q.activeGoal(a, 300_000, 120_000)
	before := q.counts()
	state := q.goalState()
	draft := opBody{"goal_id": a, "expected_version": businessField[string](t, state, "version"), "scheduled_date": rangeAfter, "amount": 20_000, "necessity": "REQUIRED"}
	preview := q.call("POST", "/savings/preview", draft, 200)
	businessMoney(t, preview, "forecast", 100_000)
	for _, response := range []opJSON{state, preview} {
		plans := businessField[[]opJSON](t, response, "plans")
		if len(plans) != 1 {
			t.Fatal("expected one saved plan")
		}
		playFields(t, plans[0], opBody{"goal_id": a})
		warcraftBounds(t, plans[0], id, 180_000)
	}
	draft["operation_id"] = id
	businessMoney(t, q.call("POST", "/savings/preview", draft, 200), "forecast", 280_000)
	q.rangeCushion(opBody{"goal_id": a}, opBody{"full_days": 12, "target_kopecks": "200000"})
	q.rangeCushion(opBody{"reserve_kopecks": 300_000}, opBody{"full_days": 30, "target_kopecks": "20000"})
	q.unchanged(before)
	q.gameAction("enable", nil)
	q.gameAction("runway", opBody{"goal_id": a, "extra_days": 1})
	q.challenge("runway", opBody{"initial_days": 12, "current_days": 12})
	q.totals(1_000_000, 980_000)
	q.send("confirm", rangePayment(q.one(rangeStart, "PLANNED", 180_000), rangeMid+"T12:00:00Z", 195_000, a, false))
	q.totals(1_000_000, 980_000)
	q.capital(1_000_000, 105_000, 1_105_000)
	q.activeGoal(a, 105_000, 105_000)
	q.challenge("runway", opBody{"current_days": 10})
	q.sources(rangeMid, id, a, a)
	warcraftBounds(t, q.rangeWindow(rangeMid, rangeEnd, map[string]string{id: rangeMid})[id], id, 195_000)
	q.send("unconfirm", awareGoalCommand(q.one(rangeMid, "CONFIRMED", 195_000).command()))
	q.activeGoal(a, 300_000, 120_000)
	q.challenge("runway", opBody{"current_days": 12})

	// Overdue payments stay in the goal forecast but fall out of runway.
	q.at(rangeAfter + "T12:00:00Z")
	q.activeGoal(a, 300_000, 120_000)
	q.rangeCushion(opBody{"goal_id": a}, opBody{"full_days": 30, "target_kopecks": "20000"})
	q.challenge("runway", opBody{"current_days": 30})
	q.send("cancel", awareGoalCommand(q.one(rangeStart, "PLANNED", 180_000).command()))
	q.activeGoal(a, 300_000, 300_000)
	q.rangeWindow(rangeMid, rangeAfter, nil)
	q.sources(rangeStart, id, a, nil)
	warcraftBounds(t, q.rangeWindow(rangeStart, rangeAfter, map[string]string{id: rangeStart})[id], id, 180_000)
	q.send("restore", awareGoalCommand(q.one(rangeStart, "CANCELLED", 180_000).command()))
	q.activeGoal(a, 300_000, 120_000)
	q.sources(rangeStart, id, a, nil)
	warcraftBounds(t, q.rangeWindow(rangeStart, rangeAfter, map[string]string{id: rangeStart})[id], id, 180_000)
}

func TestExpenseRangesIndependentSourceAndArchive(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(1_195_000, rangeMid+"T09:00:00Z", 0, rangeEnd)
	a, b := q.newGoal("Игры"), q.newGoal("Резерв")
	q.fund(b, 195_000)
	id := q.send("create", awareGoalCommand(opCreate(warcraftPlan(a), nil))).ID
	q.activeGoal(a, 0, -180_000)
	opCode(t, q.goalCommand("archive", opBody{"goal_id": a}, 409), "GOAL_HAS_PLANS")
	q.send("confirm", rangePayment(q.one(rangeStart, "PLANNED", 180_000), rangeMid+"T12:00:00Z", 195_000, b, false))
	q.sources(rangeMid, id, a, b)
	q.capital(1_000_000, 0, 1_000_000)
	for _, g := range []string{a, b} {
		q.goalCommand("archive", opBody{"goal_id": g}, 200)
	}
	q.at(rangeEnd + "T09:00:00Z")
	q.goalCommand("reconcile", opBody{"amount": 700_000}, 200)
	row := q.one(rangeMid, "CONFIRMED", 195_000)
	before := q.counts()
	opCode(t, q.reject("unconfirm", awareGoalCommand(row.command(), b), 409), "GOAL_ARCHIVED")
	q.unchanged(before)
	undo := awareGoalCommand(row.command(), a, b)
	r := q.send("unconfirm", undo)
	q.reopen()
	q.repeat("unconfirm", undo, r)
	q.activeGoal(a, 0, -180_000)
	q.activeGoal(b, 195_000, 195_000)
	q.capital(700_000, 195_000, 895_000)
	q.totals(700_000, 700_000)
	restored := q.rangeWindow(rangeEnd, rangeAfter, map[string]string{id: "ongoing"})[id]
	warcraftBounds(t, restored, id, 180_000)
	playFields(t, restored, opBody{"planned_goal_id": a, "funded_goal_id": nil})
}

func TestExpenseRangesIndependentDailyBudget(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(1_000_000, rangeMid+"T09:00:00Z", 150_000, rangeMid)
	a := q.newGoal("Игры")
	p := warcraftPlan(a)
	p["necessity"] = "OPTIONAL"
	id := q.send("create", awareGoalCommand(opCreate(p, nil))).ID
	q.activeGoal(a, 0, 0)
	q.totals(1_000_000, 850_000)
	q.evening(rangeMid, 0, 850_000)
	q.send("confirm", rangePayment(q.one(rangeStart, "PLANNED", 180_000), rangeMid+"T11:00:00Z", 120_000, nil, true))
	q.sources(rangeMid, id, a, nil)
	q.totals(880_000, 850_000)
	businessMoney(t, q.call("GET", "/forecast", nil, 200), "day_cost_remaining", 30_000)
	q.evening(rangeMid, 1, 850_000)
	q.send("delete", awareGoalCommand(q.one(rangeMid, "CONFIRMED", 120_000).command()))
	q.rangeWindow(rangeStart, rangeEnd, nil)
	q.totals(1_000_000, 850_000)
	businessMoney(t, q.call("GET", "/forecast", nil, 200), "day_cost_remaining", 150_000)
	q.activeGoal(a, 0, 0)
}

func TestExpenseRangesIndependentEditFromContinuation(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(1_000_000, rangeMid+"T09:00:00Z", 0, rangeMid)
	other := &opQA{t: t, file: q.file, now: q.now}
	other.open("second")
	other.setup(10_000, rangeMid+"T09:00:00Z", 0, rangeMid)
	id := q.send("create", awareGoalCommand(opCreate(warcraftPlan(nil), nil))).ID
	row := q.rangeWindow(rangeMid, rangeEnd, map[string]string{id: "ongoing"})[id]
	source := opEntry{ID: id, Version: businessField[string](t, row, "version")}
	exact := goalExpense(rangeEnd, 180_000, nil)
	edit := awareGoalCommand(source.edit(exact))
	a, b := q.counts(), other.counts()
	opCode(t, q.reject("edit", edit, 409), "CLIENT_UPDATE_REQUIRED")
	edit["range_aware"] = true
	other.reject("edit", edit, 404)
	other.rangeWindow(rangeMid, rangeEnd, nil)
	other.totals(10_000, 10_000)
	other.unchanged(b)
	q.unchanged(a)
	q.totals(1_000_000, 820_000)
	q.send("edit", edit)
	q.totals(1_000_000, 1_000_000) // moved beyond today's horizon
	moved := q.rangeWindow(rangeStart, rangeEnd, map[string]string{id: rangeEnd})[id]
	if moved["amount_min"] != nil || moved["date_to"] != nil {
		t.Fatal("old bounds survived explicit removal")
	}
	q.evening(rangeEnd, 1, 820_000)

	// Price only, same original key. Edit an exact plan using the old client first.
	q.send("edit", q.one(rangeEnd, "PLANNED", 180_000).edit(opPlan(rangeMid, "EXPENSE", 170_000)))
	priceOnly := warcraftPlan(nil)
	priceOnly["date"] = rangeMid
	delete(priceOnly, "date_to")
	change := awareGoalCommand(q.one(rangeMid, "PLANNED", 170_000).edit(priceOnly))
	change["range_aware"] = true
	q.send("edit", change)
	q.totals(1_000_000, 820_000)
	plan := q.one(rangeMid, "PLANNED", 180_000)
	opCode(t, q.reject("edit", awareGoalCommand(plan.edit(exact)), 409), "CLIENT_UPDATE_REQUIRED")
	q.send("confirm", rangePayment(plan, rangeMid+"T10:00:00Z", 130_001, nil, false))
	q.totals(869_999, 869_999)
	paid := q.rangeWindow(rangeMid, rangeEnd, map[string]string{id: rangeMid})[id]
	if paid["date_to"] != nil {
		t.Fatal("unexpected end date")
	}
	businessMoney(t, paid, "amount", 130_001)
	businessMoney(t, paid, "planned_amount", 180_000)
	businessMoney(t, paid, "amount_min", 130_000)
}

func TestExpenseRangesIndependentDatesOnly(t *testing.T) {
	q := newOpQA(t, "2026-07-27")
	q.setup(1_000_000, "2026-07-27T09:00:00Z", 0, rangeEnd)
	p := opPlan(rangeStart, "EXPENSE", 180_000)
	p["date_to"] = rangeEnd
	id := q.send("create", opCreate(p, nil)).ID
	plan := q.one(rangeStart, "PLANNED", 180_000)
	pay := plan.confirm("2026-07-27T11:00:00Z")
	q.reject("confirm", pay, 409)
	q.at("2026-07-29T12:00:00Z")
	// Once the start has passed, the actual purchase may predate the estimate.
	q.send("confirm", pay)
	q.totals(820_000, 820_000)
	paid := q.rangeWindow("2026-07-27", rangeEnd, map[string]string{id: "2026-07-27"})[id]
	playFields(t, paid, opBody{"status": "CONFIRMED", "date_to": rangeEnd, "scheduled_date": rangeStart})
	businessMoney(t, paid, "amount", 180_000)
	if paid["amount_min"] != nil || paid["planned_amount"] != nil {
		t.Fatal("exact price exposed as variable")
	}
}

func TestExpenseRangesIndependentOverflowByExtension(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(0, rangeStart+"T09:00:00Z", 0, rangeMid)
	const free = 180_000 - domain.MaxMoney
	q.send("create", opCreate(opPlan("2026-07-29", "EXPENSE", -free), opFact("2026-07-29T12:00:00Z", false)))
	// No change to the price or the day of the original row. Extending an
	// expired period by a single day makes the forecast underflow by one.
	p := warcraftPlan(nil)
	p["date_to"], p["amount"] = "2026-07-29", opMoney(180_001)
	id := q.send("create", awareGoalCommand(opCreate(p, nil))).ID
	q.totals(free, free)
	plan := q.one(rangeStart, "PLANNED", 180_001)
	p["date_to"] = rangeMid
	edit := awareGoalCommand(plan.edit(p))
	edit["range_aware"] = true
	before := q.counts()
	opCode(t, q.reject("edit", edit, 409), "CALCULATION_OVERFLOW")
	q.reopen()
	q.unchanged(before)
	q.totals(free, free)
	q.rangeWindow(rangeMid, rangeMid, nil)
	p["amount"] = opMoney(180_000)
	q.send("edit", edit)
	q.totals(free, -domain.MaxMoney)
	q.evening(rangeMid, 0, -domain.MaxMoney)
	row := q.rangeWindow(rangeMid, rangeMid, map[string]string{id: "ongoing"})[id]
	businessMoney(t, row, "amount", 180_000)
	playFields(t, row, opBody{"date_to": rangeMid})
}

// A single old rule can supply both an ongoing plan and its exact sibling
// today. Posting and correcting one must not hide or charge the other.
func TestExpenseRangesIndependentSiblingOnPaymentDay(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(1_000_000, rangeMid+"T09:00:00Z", 0, rangeMid)
	q.oldRule(domain.EventKindExpense, 60_000, rangeMid, rangeEnd)
	sibling := q.one(rangeMid, "PLANNED", 60_000)
	moved := q.one(rangeEnd, "PLANNED", 60_000)
	edit := awareGoalCommand(moved.edit(warcraftPlan(nil)))
	edit["range_aware"] = true
	q.send("edit", edit)
	checkPlan := func() opEntry {
		t.Helper()
		q.totals(1_000_000, 760_000)
		rows := q.rangeWindow(rangeMid, rangeEnd, map[string]string{sibling.ID: rangeMid, moved.ID: "ongoing"})
		warcraftBounds(t, rows[moved.ID], moved.ID, 180_000)
		_, day := q.day(rangeMid, 1)
		businessMoney(t, day, "required_total", 60_000)
		businessMoney(t, day, "expected_balance", 760_000)
		q.rangeCushion(opBody{"reserve_kopecks": 200_000}, opBody{"target_kopecks": "240000", "deficit_kopecks": "40000"})
		return opEntry{ID: moved.ID, Version: businessField[string](t, rows[moved.ID], "version")}
	}
	q.send("confirm", rangePayment(checkPlan(), rangeMid+"T11:00:00Z", 135_001, nil, false))
	q.reopen()
	q.totals(864_999, 804_999)
	rows := q.rangeWindow(rangeStart, rangeEnd, map[string]string{sibling.ID: rangeMid, moved.ID: rangeMid})
	playFields(t, rows[sibling.ID], opBody{"status": "PLANNED"})
	playFields(t, rows[moved.ID], opBody{"status": "CONFIRMED"})
	warcraftBounds(t, rows[moved.ID], moved.ID, 135_001)
	_, day := q.day(rangeMid, 2)
	businessMoney(t, day, "required_total", 195_001)
	paid := opEntry{ID: moved.ID, Version: businessField[string](t, rows[moved.ID], "version")}
	q.send("unconfirm", awareGoalCommand(paid.command()))
	q.send("delete", awareGoalCommand(checkPlan().command()))
	q.rangeWindow(rangeStart, rangeEnd, map[string]string{sibling.ID: rangeMid})
	q.totals(1_000_000, 940_000)
}
