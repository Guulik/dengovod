package httptransport_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func rangePrice(amount int64) savingsBody {
	return savingsBody{"amount": amount, "currency": "RUB"}
}

func rangePlan() savingsBody {
	return savingsBody{"date": "2026-07-28", "date_to": "2026-08-02", "amount_min": rangePrice(130_000),
		"kind": "EXPENSE", "necessity": "REQUIRED", "amount": rangePrice(180_000), "comment": "Warcraft", "category_id": nil}
}

func TestExpenseRangeHTTPGoalLifecycle(t *testing.T) {
	base := newOperationDaysAPI(t)
	*base.now = time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	api := savingsAPI{base, base.login("ranges")}
	api.command("reconcile", savingsBody{"amount": 500_000}, 200)
	goal := api.create("Игры")
	api.command("allocate", savingsBody{"lines": []savingsBody{{"goal_id": goal, "amount": 300_000}}}, 200)
	plan := rangePlan()
	plan["goal_id"] = goal
	created := api.call("POST", "/operations/create", api.token, savingsBody{"command_id": uuid.NewString(), "funding_aware": true, "plan": plan}, 200)
	id := businessField[string](t, created, "operation_id")
	command := func() savingsBody {
		return savingsBody{"funding_aware": true, "command_id": uuid.NewString(), "operation_id": id,
			"expected_version": businessField[string](t, api.state(), "revision")}
	}
	one := func(row savingsRow, field string) savingsRow {
		t.Helper()
		items := businessField[[]savingsRow](t, row, field)
		if len(items) != 1 {
			t.Fatalf("%s: expected one operation, got %d", field, len(items))
		}
		o := items[0]
		if businessField[string](t, o, "operation_id") != id || businessField[string](t, o, "date_to") != "2026-08-02" ||
			businessField[string](t, o, "scheduled_date") != "2026-07-28" {
			t.Fatal("lost key or dates")
		}
		businessMoney(t, o, "amount_min", 130_000)
		return o
	}
	checkWindow := func(date, status string, amount int64) {
		t.Helper()
		for _, view := range []string{"", "&view=operations"} {
			cal := api.call("GET", "/calendar?from="+date+"&to="+date+view, api.token, nil, 200)
			day := businessField[[]savingsRow](t, cal, "days")[0]
			var o savingsRow
			if status == "PLANNED" && date != "2026-07-28" {
				o = one(cal, "ongoing_ranges")
				if string(day["events"]) != "[]" {
					t.Fatal("duplicate plan on continuation day")
				}
			} else {
				if _, ok := cal["ongoing_ranges"]; ok {
					t.Fatal("unexpected continuation")
				}
				o = one(day, "events")
			}
			if businessField[string](t, o, "status") != status || businessField[string](t, o, "planned_goal_id") != goal ||
				string(o["version"]) != string(cal["version"]) {
				t.Fatal("wrong status, source or version")
			}
			businessMoney(t, o, "amount", amount)
			if status == "CONFIRMED" {
				businessMoney(t, o, "planned_amount", 180_000)
				if businessField[string](t, o, "funded_goal_id") != goal {
					t.Fatal("lost actual source")
				}
			} else if _, ok := o["planned_amount"]; ok {
				t.Fatal("unexpected planned_amount")
			}
		}
	}
	state := api.state()
	businessMoney(t, one(state, "plans"), "amount", 180_000)
	preview := api.call("POST", "/savings/preview", api.token, savingsBody{"expected_version": businessField[string](t, state, "version"),
		"goal_id": goal, "amount": 1, "scheduled_date": "2026-08-01", "necessity": "REQUIRED"}, 200)
	businessMoney(t, preview, "forecast", 119_999)
	businessMoney(t, one(preview, "plans"), "amount", 180_000)
	checkWindow("2026-07-28", "PLANNED", 180_000)
	checkWindow("2026-08-01", "PLANNED", 180_000)
	api.call("POST", "/operations/cancel", api.token, command(), 200)
	checkWindow("2026-07-28", "CANCELLED", 180_000)
	api.call("POST", "/operations/restore", api.token, command(), 200)
	for _, price := range []int64{195_000, 120_000} {
		body := command()
		fact := savingsBody{"goal_id": goal, "effective_at": api.now.UTC().Format(time.RFC3339)}
		body["fact"] = fact
		api.call("POST", "/operations/confirm", api.token, body, 400)
		fact["amount"] = rangePrice(price)
		receipt := api.call("POST", "/operations/confirm", api.token, body, 200)
		checkWindow("2026-08-01", "CONFIRMED", price)
		paid := api.state()
		businessMoney(t, paid, "free", 200_000)
		businessMoney(t, paid, "in_goals", 300_000-price)
		businessMoney(t, paid, "total", 500_000-price)
		if string(paid["plans"]) != "[]" {
			t.Fatal("paid plan remains open")
		}
		api.call("POST", "/operations/unconfirm", api.token, command(), 200)
		if !reflect.DeepEqual(receipt, api.call("POST", "/operations/confirm", api.token, body, 200)) {
			t.Fatal("lost receipt")
		}
		checkWindow("2026-08-02", "PLANNED", 180_000)
		businessMoney(t, api.state(), "in_goals", 300_000)
	}
}

func TestExpenseRangeHTTPValidation(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("range-fields")}
	initial := api.state()
	for _, bad := range []savingsBody{
		{"kind": "INCOME"}, {"date_to": "2026-07-28"}, {"date_to": "2026-07-27"}, {"date_to": "2026-07-32"}, {"date_to": nil},
		{"amount_min": nil}, {"amount_min": rangePrice(0)}, {"amount_min": rangePrice(180_000)}, {"amount_min": rangePrice(180_001)},
		{"amount_min": savingsBody{"amount": 1, "currency": "USD"}}, {"amount_min": savingsBody{"amount": 1.5, "currency": "RUB"}},
	} {
		plan := rangePlan()
		for k, v := range bad {
			plan[k] = v
		}
		api.call("POST", "/operations/create", api.token, savingsBody{"command_id": uuid.NewString(), "plan": plan}, 400)
	}
	plan := rangePlan()
	plan["date"] = "2026-07-11"
	fact := savingsBody{"effective_at": api.now.UTC().Format(time.RFC3339)}
	api.call("POST", "/operations/create", api.token, savingsBody{"command_id": uuid.NewString(), "plan": plan, "fact": fact}, 400)
	if !reflect.DeepEqual(initial, api.state()) {
		t.Fatal("rejected operations altered state")
	}
	delete(plan, "date_to")
	created := api.call("POST", "/operations/create", api.token, savingsBody{"command_id": uuid.NewString(), "plan": plan}, 200)
	cmd := savingsBody{"command_id": uuid.NewString(), "operation_id": businessField[string](t, created, "operation_id"),
		"expected_version": businessField[string](t, created, "version"), "fact": fact}
	for _, bad := range []any{nil, rangePrice(-1), rangePrice(0), rangePrice(1 << 53), savingsBody{"amount": 1, "currency": "USD"}, savingsBody{"amount": 2.5, "currency": "RUB"}} {
		fact["amount"] = bad
		api.call("POST", "/operations/confirm", api.token, cmd, 400)
	}
	delete(cmd, "fact")
	delete(plan, "amount_min")
	cmd["plan"] = plan
	savingsError(t, api.call("POST", "/operations/edit", api.token, cmd, 409), "CLIENT_UPDATE_REQUIRED")
	cmd["range_aware"] = true
	plan["date_to"] = "2026-07-12"
	edit := api.call("POST", "/operations/edit", api.token, cmd, 200)
	cmd = savingsBody{"command_id": uuid.NewString(), "operation_id": cmd["operation_id"], "expected_version": businessField[string](t, edit, "version"), "fact": fact}
	fact["amount"] = rangePrice(180_000)
	api.call("POST", "/operations/confirm", api.token, cmd, 400)
	delete(fact, "amount")
	api.call("POST", "/operations/confirm", api.token, cmd, 200)
}
