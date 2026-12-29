package httptransport_test

import "testing"

const (
	historyToday  = "2027-01-10"
	historyAnchor = historyToday + "T09:00:00Z"
	historyPlan   = "2026-12-30"
)

func historyStart(t *testing.T) *opQA {
	t.Helper()
	q := newOpQA(t, historyToday)
	q.setup(500_000, historyAnchor, 0, historyToday)
	q.totals(500_000, 500_000)
	return q
}

// Use the same explicit source and execution timestamp as the UI, including
// when the profile itself did not yet exist on the date of the payment.
func TestHistoryIndependentDecemberFacts(t *testing.T) {
	q := historyStart(t)
	post := func(kind, scheduled, when string, amount int64) {
		t.Helper()
		plan := opPlan(scheduled, kind, amount)
		fact := opFact(when, false)
		plan["goal_id"], fact["goal_id"] = nil, nil
		cmd := awareGoalCommand(opCreate(plan, fact))
		receipt := q.send("create", cmd)
		q.repeat("create", cmd, receipt)
		q.totals(500_000, 500_000)
	}
	post("INCOME", "2026-12-15", "2026-12-15T12:00:00+03:00", 1_000_000)
	post("EXPENSE", historyPlan, "2026-12-31T23:59:59+03:00", 75_000)
	q.reopen()
	q.capital(500_000, 0, 500_000)
	q.day(historyPlan, 0)
	_, income := q.day("2026-12-15", 1)
	businessMoney(t, income, "income_total", 1_000_000)
	expense := q.one("2026-12-31", "CONFIRMED", 75_000)
	if expense.Scheduled != historyPlan {
		t.Fatal("payment lost the original date")
	}
	_, day := q.day("2026-12-31", 1)
	businessMoney(t, day, "required_total", 75_000)
	playFields(t, day, opBody{"expected_balance": nil, "money_for_life": nil})
	dec := q.call("GET", "/analytics?month=2026-12", nil, 200)
	playFields(t, dec, opBody{"income_kopecks": 1_000_000, "expenses_kopecks": 75_000, "surplus_kopecks": 925_000})
	top := businessField[[]opJSON](t, dec, "largest")
	if len(top) != 1 {
		t.Fatalf("expected one historical payment, got %d", len(top))
	}
	playFields(t, top[0], opBody{"date": "2026-12-31", "amount_kopecks": 75_000})
	playFields(t, q.call("GET", "/analytics?month=2027-01", nil, 200), opBody{"income_kopecks": 0, "expenses_kopecks": 0})
	q.totals(500_000, 500_000)
}

func TestHistoryIndependentOldPlan(t *testing.T) {
	for _, tc := range []struct {
		name, end, paid string
		projected, free int64
	}{
		{"overdue_paid_in_december", "", "2026-12-31T12:00:00+03:00", 500_000, 500_000},
		{"overdue_paid_before_anchor", "", historyToday + "T08:59:59Z", 500_000, 500_000},
		{"overdue_paid_after_anchor", "", historyToday + "T09:00:01Z", 500_000, 425_000},
		{"active_range_before_anchor", historyToday, historyToday + "T08:59:59Z", 425_000, 500_000},
		{"active_range_after_anchor", historyToday, historyToday + "T09:00:01Z", 425_000, 425_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := historyStart(t)
			p := goalExpense(historyPlan, 75_000, nil)
			if tc.end != "" {
				p["date_to"] = tc.end
			}
			q.send("create", awareGoalCommand(opCreate(p, nil)))
			plan := q.one(historyPlan, "PLANNED", 75_000)
			q.totals(500_000, tc.projected)
			q.evening(historyToday, 0, tc.projected)
			businessMoney(t, q.call("GET", "/forecast", nil, 200), "required_remaining", 500_000-tc.projected)
			// An open plan is visible in historical plan statistics even when
			// it no longer contributes to the forward free-money projection.
			dec := q.call("GET", "/analytics?month=2026-12", nil, 200)
			playFields(t, dec, opBody{"expenses_kopecks": 0})
			playFields(t, businessField[opJSON](t, dec, "plan"), opBody{"expenses_kopecks": 75_000})
			cmd := awareGoalCommand(plan.command())
			fact := opFact(tc.paid, false)
			fact["goal_id"] = nil
			cmd["fact"] = fact
			receipt := q.send("confirm", cmd)
			q.repeat("confirm", cmd, receipt)
			q.totals(tc.free, tc.free)
			businessMoney(t, q.call("GET", "/forecast", nil, 200), "required_remaining", 0)
			q.day(historyPlan, 0)
			paid := q.one(tc.paid[:10], "CONFIRMED", 75_000)
			if paid.ID != plan.ID {
				t.Fatal("confirmation created a different operation")
			}
			for _, month := range []string{"2026-12", "2027-01"} {
				want := 0
				if month == tc.paid[:7] {
					want = 75_000
				}
				playFields(t, q.call("GET", "/analytics?month="+month, nil, 200), opBody{"expenses_kopecks": want})
			}
			q.send("unconfirm", awareGoalCommand(paid.command()))
			q.totals(500_000, tc.projected)
			if q.one(historyPlan, "PLANNED", 75_000).ID != plan.ID {
				t.Fatal("lost original plan")
			}
		})
	}
}

func TestHistoryIndependentOverdueGoal(t *testing.T) {
	q := historyStart(t)
	goal := q.newGoal("Отпуск")
	q.fund(goal, 200_000)
	q.send("create", awareGoalCommand(opCreate(goalExpense(historyPlan, 75_000, goal), nil)))
	q.activeGoal(goal, 200_000, 125_000)
	q.totals(300_000, 300_000)
	cmd := awareGoalCommand(q.one(historyPlan, "PLANNED", 75_000).command())
	fact := opFact("2026-12-31T12:00:00+03:00", false)
	fact["goal_id"] = goal
	cmd["fact"] = fact
	q.send("confirm", cmd)
	q.totals(300_000, 300_000)
	q.activeGoal(goal, 125_000, 125_000)
	q.capital(300_000, 125_000, 425_000)
	playFields(t, q.call("GET", "/analytics?month=2026-12", nil, 200), opBody{"expenses_kopecks": 75_000})
}
