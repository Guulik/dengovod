package httptransport_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

// The HTTP client and temporary SQLite fixture are shared with #13.
// All expected amounts below are independent, in kopecks.
const (
	goalDay      = "2026-07-10"
	goalNext     = "2026-07-11"
	goalPaid     = "2026-07-10T13:00:00Z"
	progressPath = "/savings/progress"
)

func (q *opQA) goalState() opJSON {
	q.t.Helper()
	return q.call("GET", "/savings/state", nil, 200)
}

func (q *opQA) goalCommand(action string, args opBody, status int) opJSON {
	q.t.Helper()
	args["command_id"] = uuid.NewString()
	args["expected_version"] = businessField[string](q.t, q.goalState(), "version")
	return q.call("POST", "/savings/"+action, args, status)
}

func (q *opQA) newGoal(name string) string {
	q.t.Helper()
	return businessField[string](q.t, q.goalCommand("create", opBody{"name": name}, 200), "created_goal_id")
}

func (q *opQA) fund(id string, amount int64) {
	q.t.Helper()
	q.goalCommand("allocate", opBody{"lines": []opBody{{"goal_id": id, "amount": amount}}}, 200)
}

func (q *opQA) capital(free, goals, total int64) {
	q.t.Helper()
	state := q.goalState()
	businessMoney(q.t, state, "free", free)
	businessMoney(q.t, state, "in_goals", goals)
	businessMoney(q.t, state, "total", total)
}

func goalRow(t *testing.T, out opJSON, field, id string) opJSON {
	t.Helper()
	for _, row := range businessField[[]opJSON](t, out, "goals") {
		if businessField[string](t, row, field) == id {
			return row
		}
	}
	t.Fatal("goal missing from owner's response")
	return nil
}

func (q *opQA) activeGoal(id string, balance, forecast int64) {
	q.t.Helper()
	row := goalRow(q.t, q.goalState(), "id", id)
	if string(row["archived_at"]) != "null" {
		q.t.Fatal("goal is not active")
	}
	businessMoney(q.t, row, "balance", balance)
	businessMoney(q.t, row, "forecast", forecast)
}

func awareGoalCommand(cmd opBody, restore ...string) opBody {
	cmd["funding_aware"] = true
	if len(restore) > 0 {
		cmd["restore_archived_goal_ids"] = restore
	}
	return cmd
}

func goalExpense(day string, amount int64, source any) opBody {
	p := opPlan(day, "EXPENSE", amount)
	p["goal_id"] = source
	return p
}

func goalPayment(row opEntry, source any, marked bool) opBody {
	cmd := awareGoalCommand(row.command())
	fact := opFact(goalPaid, marked)
	fact["goal_id"] = source
	cmd["fact"] = fact
	return cmd
}

// Both calendar views must distinguish the original plan from the posted source.
func (q *opQA) sources(day, id string, planned, paid any) {
	q.t.Helper()
	for _, view := range []string{"", "&view=operations"} {
		out := q.call("GET", "/calendar?from="+day+"&to="+day+view, nil, 200)
		rows := businessField[[]opJSON](q.t, businessField[[]opJSON](q.t, out, "days")[0], "events")
		if len(rows) != 1 || businessField[string](q.t, rows[0], "operation_id") != id {
			q.t.Fatal("lost, replaced or duplicated operation")
		}
		for key, source := range (opBody{"planned_goal_id": planned, "funded_goal_id": paid}) {
			want, err := json.Marshal(source)
			if err != nil || string(rows[0][key]) != string(want) {
				q.t.Fatalf("wrong %s in calendar %q", key, view)
			}
		}
	}
}

func TestGoalsIndependentReconciliation(t *testing.T) {
	for _, order := range []string{"purchase_first", "reconcile_first"} {
		t.Run(order, func(t *testing.T) {
			q := newOpQA(t, goalDay)
			q.setup(10_000_000, "2026-07-10T09:00:00Z", 50_000, goalNext)
			a, b := q.newGoal("Отпуск"), q.newGoal("Резерв")
			q.fund(b, 3_000_000)
			q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 1_000_000, a), nil)))
			q.at(goalPaid)
			reconcile := func() {
				q.at("2026-07-11T08:00:00Z")
				q.goalCommand("reconcile", opBody{"amount": 7_000_000}, 200)
			}
			if order == "reconcile_first" {
				reconcile()
			}
			plan := q.one(goalDay, "PLANNED", 1_000_000)
			before := q.counts()
			q.reject("confirm", goalPayment(plan, b, true), 400)
			q.unchanged(before)
			pay := goalPayment(plan, b, false)
			paid := q.send("confirm", pay)
			if order == "purchase_first" {
				reconcile()
			}
			q.reopen()
			q.repeat("confirm", pay, paid)
			q.sources(goalDay, plan.ID, a, b)
			check := func(inGoals, total int64) {
				t.Helper()
				q.capital(7_000_000, inGoals, total)
				q.totals(7_000_000, 6_950_000)
				q.evening(goalDay, 1, 6_950_000)
				// Query the closed day before the later anchor, after the actual payment.
				past, err := q.store.SavingsState(t.Context(), q.owner, func() time.Time { return q.now.Add(-12 * time.Hour) })
				if err != nil || past.Goals[uuid.MustParse(b)].Balance != inGoals || past.Total == nil || *past.Total != total {
					t.Fatalf("wrong balance on the day of purchase: %v", err)
				}
			}
			check(2_000_000, 9_000_000)
			q.activeGoal(a, 0, 0)
			undo := awareGoalCommand(q.one(goalDay, "CONFIRMED", 1_000_000).command())
			receipt := q.send("unconfirm", undo)
			if !receipt.Restored {
				t.Fatal("plan not restored")
			}
			q.reopen()
			q.repeat("unconfirm", undo, receipt)
			check(3_000_000, 10_000_000)
			q.activeGoal(a, 0, -1_000_000)
			q.activeGoal(b, 3_000_000, 3_000_000)
			q.sources(goalDay, plan.ID, a, nil)
			restored := q.one(goalDay, "PLANNED", 1_000_000)
			q.send("confirm", goalPayment(restored, a, false))
			q.repeat("unconfirm", undo, receipt)
			q.sources(goalDay, plan.ID, a, a)
			q.activeGoal(a, -1_000_000, -1_000_000)
			q.capital(7_000_000, 2_000_000, 9_000_000)
		})
	}
}

func TestGoalsIndependentArchiveCorrection(t *testing.T) {
	for _, action := range []string{"unconfirm", "delete"} {
		t.Run(action, func(t *testing.T) {
			q := newOpQA(t, goalDay)
			q.setup(5_000_000, "2026-07-10T09:00:00Z", 0, goalDay)
			plan, paid := q.newGoal("Отпуск"), q.newGoal("Резерв")
			q.fund(paid, 1_000_000)
			q.at(goalPaid)
			fact := opFact(goalPaid, false)
			fact["goal_id"] = paid
			r := q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 1_000_000, plan), fact)))
			for _, id := range []string{plan, paid} {
				q.goalCommand("archive", opBody{"goal_id": id}, 200)
			}
			q.capital(4_000_000, 0, 4_000_000)
			row := q.one(goalDay, "CONFIRMED", 1_000_000)
			before := q.counts()
			// Missing one consent or including an unrelated goal must be atomic.
			if action == "unconfirm" {
				opCode(t, q.reject(action, awareGoalCommand(row.command(), paid), 409), "GOAL_ARCHIVED")
			} else {
				q.reject(action, awareGoalCommand(row.command(), paid, plan), 400)
			}
			q.reopen()
			q.unchanged(before)
			archived := func(id string) {
				t.Helper()
				row := goalRow(t, q.goalState(), "id", id)
				if string(row["archived_at"]) == "null" {
					t.Fatal("unexpected restoration")
				}
				businessMoney(t, row, "balance", 0)
			}
			archived(plan)
			archived(paid)
			restore := []string{paid}
			if action == "unconfirm" {
				restore = append(restore, plan)
			}
			cmd := awareGoalCommand(row.command(), restore...)
			receipt := q.send(action, cmd)
			q.reopen()
			q.repeat(action, cmd, receipt)
			q.capital(4_000_000, 1_000_000, 5_000_000)
			q.activeGoal(paid, 1_000_000, 1_000_000)
			if action == "unconfirm" {
				if !receipt.Restored {
					t.Fatal("missing original plan")
				}
				q.activeGoal(plan, 0, -1_000_000)
				q.sources(goalDay, r.ID, plan, nil)
			} else {
				archived(plan)
				q.day(goalDay, 0)
			}
		})
	}
}

func targetRequest(id, seq string, amount any) opBody {
	return opBody{"command_id": uuid.NewString(), "goal_id": id, "expected_sequence": seq, "target_kopecks": amount}
}

func (q *opQA) checkProgress(id, seq string, target, remaining, percent any, reached bool) {
	q.t.Helper()
	out := q.call("GET", progressPath, nil, 200)
	if string(out["version"]) != string(q.goalState()["version"]) {
		q.t.Fatal("progress is not on the financial snapshot")
	}
	row := goalRow(q.t, out, "goal_id", id)
	for field, value := range (opBody{"sequence": seq, "target_kopecks": target, "remaining_kopecks": remaining, "percent": percent, "reached": reached}) {
		want, err := json.Marshal(value)
		if err != nil || string(row[field]) != string(want) {
			q.t.Fatalf("progress %s: got %s, want %s", field, row[field], want)
		}
	}
}

func TestGoalsIndependentFundingAndProgress(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(1_000_000, "2026-07-10T09:00:00Z", 60_000, goalDay)
	id := q.newGoal("Резерв")
	q.fund(id, 100_000)
	q.at(goalPaid)
	create := q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 40_000, id), nil)))
	row := q.one(goalDay, "PLANNED", 40_000)
	q.activeGoal(id, 100_000, 60_000)
	q.checkProgress(id, "0", nil, nil, nil, false)
	before := q.counts()
	state := q.goalState()
	q.call("POST", progressPath, targetRequest(id, "0", 100_000), 200)
	q.unchanged(before)
	if !reflect.DeepEqual(state, q.goalState()) {
		t.Fatal("target changed financial state")
	}
	q.checkProgress(id, "1", "100000", "0", 100, true)
	q.totals(900_000, 840_000)

	// Planned from the goal, actually paid from FREE. 20,000 of today's cost remains.
	q.send("confirm", goalPayment(row, nil, true))
	q.sources(goalDay, create.ID, id, nil)
	q.capital(860_000, 100_000, 960_000)
	q.totals(860_000, 840_000)
	q.activeGoal(id, 100_000, 100_000)
	q.checkProgress(id, "1", "100000", "0", 100, true)
	q.send("unconfirm", awareGoalCommand(q.one(goalDay, "CONFIRMED", 40_000).command()))
	q.activeGoal(id, 100_000, 60_000)
	q.totals(900_000, 840_000)

	// Same key, reversed sources. Only the FREE plan affects the initial forecast.
	q.send("edit", awareGoalCommand(q.one(goalDay, "PLANNED", 40_000).edit(goalExpense(goalDay, 40_000, nil))))
	q.totals(900_000, 800_000)
	q.send("confirm", goalPayment(q.one(goalDay, "PLANNED", 40_000), id, false))
	q.sources(goalDay, create.ID, nil, id)
	q.totals(900_000, 840_000)
	q.capital(900_000, 60_000, 960_000)
	q.checkProgress(id, "1", "100000", "40000", 60, false)
	q.send("unconfirm", awareGoalCommand(q.one(goalDay, "CONFIRMED", 40_000).command()))
	q.sources(goalDay, create.ID, nil, nil)
	q.totals(900_000, 800_000)
	q.checkProgress(id, "1", "100000", "0", 100, true)
}

func TestGoalsIndependentProgressLimitsAndPrivacy(t *testing.T) {
	q := newOpQA(t, goalDay)
	other := *q
	other.open("other")
	a, b := q.newGoal("Отпуск"), q.newGoal("Резерв")
	own := other.newGoal("Отпуск")
	before := q.counts()
	set := targetRequest(a, "0", domain.MaxMoney)
	receipt := q.call("POST", progressPath, set, 200)
	q.call("POST", progressPath, targetRequest(b, "0", domain.MaxMoney), 200)
	q.unchanged(before)
	// Without an anchor a signed internal move can still be measured exactly.
	q.goalCommand("move", opBody{"from_goal_id": a, "to_goal_id": b, "amount": domain.MaxMoney}, 200)
	state := q.goalState()
	businessMoney(t, state, "in_goals", 0)
	if string(state["free"]) != "null" || string(state["total"]) != "null" {
		t.Fatal("invented free balance or capital")
	}
	q.checkProgress(a, "1", "9007199254740991", "18014398509481982", 0, false)
	q.checkProgress(b, "1", "9007199254740991", "0", 100, true)
	q.goalCommand("move", opBody{"from_goal_id": b, "to_goal_id": a, "amount": 1}, 200)
	q.checkProgress(b, "1", "9007199254740991", "1", 99, false)
	q.checkProgress(a, "1", "9007199254740991", "18014398509481981", 0, false)
	opCode(t, q.goalCommand("archive", opBody{"goal_id": a}, 409), "GOAL_NOT_EMPTY")

	// A foreign ID is indistinguishable from a missing ID, even with a valid command key.
	otherBefore := other.counts()
	foreign := other.call("POST", progressPath, set, 404)
	absent := other.call("POST", progressPath, targetRequest(uuid.NewString(), "0", 100), 404)
	if !reflect.DeepEqual(foreign, absent) {
		t.Fatal("foreign goal revealed")
	}
	list := other.call("GET", progressPath, nil, 200)
	if len(businessField[[]opJSON](t, list, "goals")) != 1 {
		t.Fatal("visible foreign progress")
	}
	other.checkProgress(own, "0", nil, nil, nil, false)
	other.reject("create", awareGoalCommand(opCreate(goalExpense(goalDay, 1, a), nil)), 404)
	other.unchanged(otherBefore)

	state = q.goalState()
	before = q.counts()
	q.call("POST", progressPath, targetRequest(a, "1", nil), 200)
	q.reopen()
	if !reflect.DeepEqual(receipt, q.call("POST", progressPath, set, 200)) {
		t.Fatal("replay lost original receipt")
	}
	q.checkProgress(a, "2", nil, nil, nil, false)
	q.unchanged(before)
	if !reflect.DeepEqual(state, q.goalState()) {
		t.Fatal("target replay changed savings")
	}
}

func TestGoalsIndependentOverdueAndArchive(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(2_000_000, "2026-07-10T09:00:00Z", 0, goalDay)
	id := q.newGoal("Отель")
	q.fund(id, 1_000_000)
	q.send("create", awareGoalCommand(opCreate(goalExpense("2026-07-09", 300_000, id), nil)))
	tomorrow := q.send("create", awareGoalCommand(opCreate(goalExpense(goalNext, 800_000, id), nil)))
	opt := goalExpense("2026-07-08", 500_000, id)
	opt["necessity"] = "OPTIONAL"
	q.send("create", awareGoalCommand(opCreate(opt, nil)))
	q.activeGoal(id, 1_000_000, 700_000)
	q.totals(1_000_000, 1_000_000)
	before := q.counts()
	preview := q.call("POST", "/savings/preview", opBody{
		"expected_version": businessField[string](t, q.goalState(), "version"),
		"operation_id":     tomorrow.ID, "goal_id": id, "scheduled_date": goalNext, "amount": 800_000, "necessity": "REQUIRED",
	}, 200)
	businessMoney(t, preview, "forecast", -100_000)
	plans := businessField[[]opJSON](t, preview, "plans")
	if len(plans) != 1 || businessField[string](t, plans[0], "scheduled_date") != "2026-07-09" {
		t.Fatal("preview must only list the overdue required plan")
	}
	q.unchanged(before)
	q.send("cancel", awareGoalCommand(q.one("2026-07-09", "PLANNED", 300_000).command()))
	q.send("delete", awareGoalCommand(q.one(goalNext, "PLANNED", 800_000).command()))
	q.goalCommand("return", opBody{"goal_id": id, "amount": 1_000_000}, 200)
	q.activeGoal(id, 0, 0)
	opCode(t, q.goalCommand("archive", opBody{"goal_id": id}, 409), "GOAL_HAS_PLANS")
	q.send("cancel", awareGoalCommand(q.one("2026-07-08", "PLANNED", 500_000).command()))
	q.goalCommand("archive", opBody{"goal_id": id}, 200)
	opCode(t, q.call("POST", progressPath, targetRequest(id, "0", 1), 409), "GOAL_ARCHIVED")
	row := q.one("2026-07-09", "CANCELLED", 300_000)
	cmd := awareGoalCommand(row.command(), id)
	r := q.send("restore", cmd)
	q.repeat("restore", cmd, r)
	q.activeGoal(id, 0, -300_000)
	q.one("2026-07-08", "CANCELLED", 500_000)
	q.capital(2_000_000, 0, 2_000_000)
}

// The last reconciliation makes today's capital safe, but undo would add
// one kopeck to an earlier period whose capital was already at the limit.
func TestGoalsIndependentHiddenOverflow(t *testing.T) {
	q := newOpQA(t, goalDay)
	q.setup(1, "2026-07-10T09:00:00Z", 0, goalNext)
	id := q.newGoal("Резерв")
	q.fund(id, 1)
	q.call("POST", progressPath, targetRequest(id, "0", 1), 200)
	q.at(goalPaid)
	fact := opFact(goalPaid, false)
	fact["goal_id"] = id
	r := q.send("create", awareGoalCommand(opCreate(goalExpense(goalDay, 1, id), fact)))
	q.goalCommand("archive", opBody{"goal_id": id}, 200)
	q.at("2026-07-10T14:00:00Z")
	q.goalCommand("reconcile", opBody{"amount": domain.MaxMoney}, 200)
	q.at("2026-07-11T08:00:00Z")
	q.goalCommand("reconcile", opBody{"amount": 0}, 200)
	before := q.counts()
	original := q.goalState()
	row := q.one(goalDay, "CONFIRMED", 1)
	for _, action := range []string{"unconfirm", "delete"} {
		opCode(t, q.reject(action, awareGoalCommand(row.command(), id), 409), "CALCULATION_OVERFLOW")
	}
	q.reopen()
	q.unchanged(before)
	if !reflect.DeepEqual(original, q.goalState()) {
		t.Fatal("failed correction changed archived goal")
	}
	q.checkProgress(id, "1", "1", "1", 0, false)
	q.sources(goalDay, r.ID, id, id)
	q.capital(0, 0, 0)
}
