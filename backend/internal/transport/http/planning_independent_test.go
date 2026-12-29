package httptransport_test

import (
	"encoding/json"
	"reflect"
	"testing"
)

const budgetStart = "2027-04-01"

func (q *opQA) budgetReport(method, path string, body opBody, status int) opJSON {
	q.t.Helper()
	w := q.request(method, path, body)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		q.t.Fatalf("%s %s: got HTTP %d cache %q, want %d no-store", method, path, w.Code, w.Header().Get("Cache-Control"), status)
	}
	var result opJSON
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		q.t.Fatal(err)
	}
	return result
}

func (q *opQA) planningReport() opJSON {
	q.t.Helper()
	return q.budgetReport("GET", "/planning", nil, 200)
}

func trialPurchase(day string, amount int64, goal any) opBody {
	return opBody{"date": day, "amount_kopecks": amount, "goal_id": goal}
}

func (q *opQA) tryPurchases(items ...opBody) opJSON {
	q.t.Helper()
	return q.budgetReport("POST", "/planning", opBody{"purchases": items}, 200)
}

func budgetGap(t *testing.T, model opJSON, date, shortfall string, recovery any) []opJSON {
	t.Helper()
	gap := businessField[opJSON](t, model, "first_gap")
	playFields(t, gap, opBody{"date": date, "shortfall_kopecks": shortfall, "recovery_date": recovery})
	return businessField[[]opJSON](t, gap, "causes")
}

func (q *opQA) budgetPlan(day, kind, name string, amount int64) {
	q.t.Helper()
	p := opPlan(day, kind, amount)
	p["comment"] = name
	q.send("create", opCreate(p, nil))
}

func TestPlanningIndependentRecovery(t *testing.T) {
	q := newOpQA(t, "2027-07-01")
	q.setup(500_000, "2027-07-01T09:00:00Z", 0, "2027-07-04")
	q.budgetPlan("2027-07-02", "EXPENSE", "Аренда", 600_000)
	q.budgetPlan("2027-07-03", "EXPENSE", "Связь", 50_000)
	q.budgetPlan("2027-07-04", "INCOME", "Зарплата", 800_000)
	q.totals(500_000, 650_000)
	q.evening("2027-07-02", 1, -100_000)
	q.evening("2027-07-03", 1, -150_000)
	q.evening("2027-07-04", 1, 650_000)
	out := q.planningReport()
	playFields(t, out, opBody{"free_kopecks": "500000", "simulation": nil, "today": "2027-07-01", "through": "2028-06-30"})
	cash := businessField[opJSON](t, out, "cash")
	days := businessField[[]opJSON](t, cash, "days")
	if len(days) != 366 {
		t.Fatalf("got %d days, want 366", len(days))
	}
	for i, want := range []string{"500000", "-100000", "-150000", "650000"} {
		playFields(t, days[i], opBody{"balance_kopecks": want})
	}
	playFields(t, days[365], opBody{"date": "2028-06-30", "balance_kopecks": "650000"})
	playFields(t, cash, opBody{"end_kopecks": "650000", "daily_kopecks": "0"})
	playFields(t, businessField[opJSON](t, cash, "minimum"), opBody{"date": "2027-07-03", "balance_kopecks": "-150000"})
	causes := budgetGap(t, cash, "2027-07-02", "100000", "2027-07-04")
	if len(causes) != 2 {
		t.Fatalf("expected both dated expenses in the gap, got %d causes", len(causes))
	}
	playFields(t, causes[0], opBody{"date": "2027-07-02", "kind": "required", "name": "Аренда", "amount_kopecks": "600000"})
	playFields(t, causes[1], opBody{"date": "2027-07-03", "kind": "required", "name": "Связь", "amount_kopecks": "50000"})
}

func TestPlanningIndependentFactRangeAndReserve(t *testing.T) {
	q := newOpQA(t, rangeMid)
	q.setup(500_000, rangeMid+"T09:00:00Z", 100_000, rangeEnd)
	q.send("create", opCreate(opPlan(rangeMid, "EXPENSE", 40_000), opFact(rangeMid+"T10:00:00Z", true)))
	q.send("create", awareGoalCommand(opCreate(warcraftPlan(nil), nil)))
	expired := opPlan("2026-07-27", "EXPENSE", 90_000)
	expired["date_to"] = "2026-07-29"
	q.send("create", opCreate(expired, nil))
	q.totals(460_000, 120_000)
	q.evening(rangeMid, 1, 220_000)
	q.evening(rangeEnd, 0, 120_000)
	out := q.planningReport()
	playFields(t, out, opBody{"free_kopecks": "460000"})
	cash := businessField[opJSON](t, out, "cash")
	days := businessField[[]opJSON](t, cash, "days")
	for i, want := range []string{"220000", "120000", "20000", "-80000"} {
		playFields(t, days[i], opBody{"balance_kopecks": want})
	}
	causes := budgetGap(t, cash, "2026-08-02", "80000", nil)
	for _, cause := range causes {
		playFields(t, cause, opBody{"kind": "reserve", "amount_kopecks": "100000"})
	}
	if len(causes) == 0 {
		t.Fatal("daily reserve missing")
	}
	// The lower actual price replaces the maximum. An optional plan
	// reduces the evening projection but not money for life.
	q.send("confirm", rangePayment(q.one(rangeStart, "PLANNED", 180_000), rangeMid+"T11:00:00Z", 120_000, nil, false))
	optional := opPlan(rangeMid, "EXPENSE", 30_000)
	optional["necessity"] = "OPTIONAL"
	q.send("create", opCreate(optional, nil))
	q.totals(340_000, 180_000)
	q.evening(rangeMid, 3, 250_000)
	cash = businessField[opJSON](t, q.planningReport(), "cash")
	playFields(t, businessField[[]opJSON](t, cash, "days")[0], opBody{"balance_kopecks": "250000"})
}

func TestPlanningIndependentShiftPurchases(t *testing.T) {
	q := newOpQA(t, "2027-07-01")
	q.setup(500_000, "2027-07-01T09:00:00Z", 0, "2027-07-03")
	q.budgetPlan("2027-07-03", "INCOME", "Аванс", 400_000)
	before := q.counts()
	original := q.planningReport()
	cash := businessField[opJSON](t, original, "cash")
	playFields(t, cash, opBody{"first_gap": nil, "daily_kopecks": "2459", "end_kopecks": "900000"})
	one, two := trialPurchase("2027-07-01", 300_000, nil), trialPurchase("2027-07-02", 300_000, nil)
	result := q.tryPurchases(one, two)
	if !reflect.DeepEqual(cash, businessField[opJSON](t, result, "cash")) || !reflect.DeepEqual(result, q.tryPurchases(one, two)) {
		t.Fatal("simulation differs on replay or changed the baseline")
	}
	sim := businessField[opJSON](t, result, "simulation")
	budgetGap(t, sim, "2027-07-02", "100000", "2027-07-03")
	days := businessField[[]opJSON](t, sim, "days")
	if len(days) != 366 {
		t.Fatalf("expected 366 simulated evenings, got %d", len(days))
	}
	for i, want := range []string{"200000", "-100000", "300000"} {
		playFields(t, days[i], opBody{"balance_kopecks": want})
	}
	// Only the purchase crossing the limit moves, all other dates stay put.
	playFields(t, sim, opBody{"daily_kopecks": "0", "end_kopecks": "300000", "safe_date": "2027-07-03", "safe_purchase_index": 1})
	shifted := q.tryPurchases(one, trialPurchase("2027-07-03", 300_000, nil))
	playFields(t, businessField[opJSON](t, shifted, "simulation"), opBody{"first_gap": nil, "daily_kopecks": "819", "safe_date": nil, "safe_purchase_index": nil})
	// Original index is preserved when the client sends dates out of order.
	reversed := q.tryPurchases(two, one)
	playFields(t, businessField[opJSON](t, reversed, "simulation"), opBody{"safe_date": "2027-07-03", "safe_purchase_index": 0})
	if !reflect.DeepEqual(sim["days"], businessField[opJSON](t, reversed, "simulation")["days"]) {
		t.Fatal("reordering inputs changed daily balances")
	}
	tie := businessField[opJSON](t, q.tryPurchases(one, one), "simulation")
	budgetGap(t, tie, "2027-07-01", "100000", "2027-07-03")
	playFields(t, tie, opBody{"safe_date": "2027-07-03", "safe_purchase_index": 1})
	// The three repeated purchases fit after payday, but shifting one leaves a gap.
	repeated := q.tryPurchases(one, one, one)
	unsolved := businessField[opJSON](t, repeated, "simulation")
	budgetGap(t, unsolved, "2027-07-01", "400000", "2027-07-03")
	playFields(t, unsolved, opBody{"end_kopecks": "0", "safe_date": nil, "safe_purchase_index": nil})
	q.reopen()
	q.unchanged(before)
	q.totals(500_000, 900_000)
	if !reflect.DeepEqual(original, q.planningReport()) {
		t.Fatal("reset did not restore the baseline")
	}
}

func budgetGoal(t *testing.T, goals opJSON, id string) opJSON {
	t.Helper()
	for _, item := range businessField[[]opJSON](t, goals, "items") {
		if businessField[string](t, item, "goal_id") == id {
			return item
		}
	}
	t.Fatal("active goal missing")
	return nil
}

func (q *opQA) budgetTarget(id string, amount int64, deadline string) {
	q.t.Helper()
	q.call("POST", progressPath, targetRequest(id, "0", amount), 200)
	q.savePlan(independentPlanCommand(id, "0", nil, deadline), "1")
}

func TestPlanningIndependentSharedFunds(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(1_000_000, budgetStart+"T09:00:00Z", 0, "2027-05-02")
	q.budgetPlan("2027-05-02", "INCOME", "Аванс", 500_000)
	a, b := q.newGoal("Курс"), q.newGoal("Отпуск")
	q.fund(a, 200_000)
	q.budgetTarget(a, 800_000, "2027-05-01")
	q.budgetTarget(b, 400_000, "2027-05-01")
	// Monthly preference and an obligation from the goal aren't additional
	// monthly contributions from free funds.
	q.savePlan(independentPlanCommand(a, "1", 90_000, "2027-05-01"), "2")
	q.send("create", awareGoalCommand(opCreate(goalExpense("2027-03-31", 70_000, a), nil)))
	optional := goalExpense(budgetStart, 30_000, a)
	optional["necessity"] = "OPTIONAL"
	q.send("create", awareGoalCommand(opCreate(optional, nil)))
	q.activeGoal(a, 200_000, 130_000)
	q.capital(800_000, 200_000, 1_000_000)
	before, state := q.counts(), q.goalState()
	out := q.planningReport()
	playFields(t, businessField[opJSON](t, out, "cash"), opBody{"first_gap": nil, "end_kopecks": "1300000"})
	goals := businessField[opJSON](t, out, "goals")
	playFields(t, goals, opBody{"required_kopecks": "1000000", "complete": true})
	playFields(t, budgetGoal(t, goals, a), opBody{"required_kopecks": "600000", "monthly_kopecks": "90000", "balance_kopecks": "200000", "contributions": 1})
	playFields(t, budgetGoal(t, goals, b), opBody{"required_kopecks": "400000", "contributions": 1})
	budgetGap(t, goals, "2027-05-01", "200000", "2027-05-02")
	q.unchanged(before)
	if !reflect.DeepEqual(state, q.goalState()) {
		t.Fatal("hypothetical transfers altered savings")
	}
}

func TestPlanningIndependentNegativeReserve(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(455_000, budgetStart+"T09:00:00Z", 0, "2027-05-01")
	q.call("POST", "/day-cost-overrides", opBody{"date_from": budgetStart, "date_to": "2027-04-30", "daily_amount": opMoney(15_000)}, 201)
	a, b := q.newGoal("Ремонт"), q.newGoal("Дом")
	q.goalCommand("move", opBody{"from_goal_id": a, "to_goal_id": b, "amount": 5_000}, 200)
	q.budgetTarget(a, 5_000, "2027-05-01")
	q.budgetTarget(b, 5_000, "2027-05-01")
	q.evening("2027-05-01", 0, 5_000)
	report := q.planningReport()
	goals := businessField[opJSON](t, report, "goals")
	playFields(t, budgetGoal(t, goals, a), opBody{"balance_kopecks": "-5000", "remaining_kopecks": "10000", "required_kopecks": "10000"})
	playFields(t, budgetGoal(t, goals, b), opBody{"status": "reached", "remaining_kopecks": "0"})
	playFields(t, goals, opBody{"required_kopecks": "10000"})
	budgetGap(t, goals, "2027-05-01", "5000", nil)
	playFields(t, businessField[opJSON](t, report, "cash"), opBody{"end_kopecks": "5000", "first_gap": nil})
	q.capital(455_000, 0, 455_000)
}

func TestPlanningIndependentRunway(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(50_000_000, budgetStart+"T09:00:00Z", 100_000, "2027-05-01")
	id := q.newGoal("Подушка")
	q.fund(id, 1_000_000)
	q.budgetTarget(id, 1_000_000, "2027-05-01")
	read := func() []opJSON {
		t.Helper()
		return []opJSON{q.goalState(), q.readSavingsPlan(id), q.call("GET", "/forecast", nil, 200),
			q.call("GET", "/calendar?from=2027-04-01&to=2027-05-01", nil, 200), q.game(),
			q.call("POST", "/calculators/cushion/calendar", opBody{"goal_id": id, "target_days": 30}, 200)}
	}
	before, counts := read(), q.counts()
	playFields(t, businessField[opJSON](t, before[5], "base"), opBody{"full_days": 10})
	out := q.tryPurchases(trialPurchase(budgetStart, 100_000, id), trialPurchase(budgetStart, 200_000, id))
	cash := businessField[opJSON](t, out, "cash")
	sim := businessField[opJSON](t, out, "simulation")
	playFields(t, cash, opBody{"end_kopecks": "12400000"})
	if !reflect.DeepEqual(cash["days"], sim["days"]) {
		t.Fatal("goal purchase changed free evening balances")
	}
	playFields(t, budgetGoal(t, businessField[opJSON](t, out, "goals"), id), opBody{"status": "reached"})
	playFields(t, budgetGoal(t, businessField[opJSON](t, sim, "goals"), id), opBody{"remaining_kopecks": "300000", "required_kopecks": "300000"})
	rows := businessField[[]opJSON](t, sim, "runways")
	if len(rows) != 1 {
		t.Fatal("expected a single combined runway")
	}
	playFields(t, rows[0], opBody{"goal_id": id, "before_days": 10, "after_days": 7})
	// A purchase after the reserve is exhausted cannot shorten the first ten days.
	late := businessField[opJSON](t, q.tryPurchases(trialPurchase("2027-05-02", 300_000, id)), "simulation")
	playFields(t, businessField[[]opJSON](t, late, "runways")[0], opBody{"before_days": 10, "after_days": 10})
	playFields(t, budgetGoal(t, businessField[opJSON](t, late, "goals"), id), opBody{"remaining_kopecks": "0"})
	q.reopen()
	q.unchanged(counts)
	if !reflect.DeepEqual(before, read()) {
		t.Fatal("simulation changed the calendar, budget, goal, play or runway")
	}
}

func TestPlanningIndependentWindowAndUnknown(t *testing.T) {
	q := newOpQA(t, "2027-06-20")
	a, b, c := q.newGoal("Срочно"), q.newGoal("Пусто"), q.newGoal("Архив")
	q.budgetTarget(a, 600_000, "2027-07-01")
	q.goalCommand("archive", opBody{"goal_id": c}, 200)
	out := q.tryPurchases(trialPurchase("2027-06-20", 100, nil))
	playFields(t, out, opBody{"free_kopecks": nil, "cash": nil})
	playFields(t, businessField[opJSON](t, out, "simulation"), opBody{"days": []any{}, "first_gap": nil, "minimum": nil, "daily_kopecks": nil, "end_kopecks": nil, "safe_date": nil, "safe_purchase_index": nil})
	goals := businessField[opJSON](t, out, "goals")
	if len(businessField[[]opJSON](t, goals, "items")) != 2 {
		t.Fatal("archive included or missing active goal")
	}
	playFields(t, goals, opBody{"complete": false, "required_kopecks": "0"})
	playFields(t, budgetGoal(t, goals, a), opBody{"status": "lump_sum", "remaining_kopecks": "600000"})
	playFields(t, budgetGoal(t, goals, b), opBody{"status": "missing_target"})
	q.goalCommand("reconcile", opBody{"amount": 600_000}, 200)
	q.budgetTarget(b, 100, "2028-06-20")
	last := "2028-06-19"
	result := q.tryPurchases(trialPurchase(last, 600_001, nil))
	playFields(t, result, opBody{"through": last})
	playFields(t, businessField[opJSON](t, result, "goals"), opBody{"complete": false})
	sim := businessField[opJSON](t, result, "simulation")
	budgetGap(t, sim, last, "1", nil)
	playFields(t, sim, opBody{"safe_date": nil, "safe_purchase_index": nil})
	before := q.counts()
	for _, bad := range [][]opBody{{trialPurchase("2028-06-20", 1, nil)}, {trialPurchase(last, 0, nil)}, {}, make([]opBody, 21)} {
		if len(bad) == 21 {
			for i := range bad {
				bad[i] = trialPurchase(last, 1, nil)
			}
		}
		q.budgetReport("POST", "/planning", opBody{"purchases": bad}, 400)
	}
	penny := businessField[opJSON](t, q.tryPurchases(trialPurchase(last, 1, nil)), "simulation")
	playFields(t, penny, opBody{"end_kopecks": "599999", "first_gap": nil})
	q.unchanged(before)
}

func TestPlanningIndependentSecondDip(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(10_000, budgetStart+"T09:00:00Z", 0, "2027-04-05")
	q.budgetPlan("2027-04-02", "EXPENSE", "Связь", 10_000)
	q.budgetPlan("2027-04-03", "INCOME", "Аванс", 6_000)
	q.budgetPlan("2027-04-04", "EXPENSE", "Счёт", 6_000)
	q.budgetPlan("2027-04-05", "INCOME", "Доход", 20_000)
	out := q.tryPurchases(trialPurchase(budgetStart, 2_000, nil))
	cash := businessField[opJSON](t, out, "cash")
	playFields(t, cash, opBody{"daily_kopecks": "0", "first_gap": nil, "end_kopecks": "20000"})
	playFields(t, businessField[opJSON](t, cash, "minimum"), opBody{"date": "2027-04-02", "balance_kopecks": "0"})
	sim := businessField[opJSON](t, out, "simulation")
	budgetGap(t, sim, "2027-04-02", "2000", "2027-04-03")
	// The first recovery does not cover the bill on the fourth.
	playFields(t, sim, opBody{"safe_date": "2027-04-05", "safe_purchase_index": 0})
}

func TestPlanningIndependentShortMonth(t *testing.T) {
	q := newOpQA(t, "2028-01-31")
	q.setup(9_999, "2028-01-31T09:00:00Z", 0, "2028-04-30")
	id := q.newGoal("Ремонт")
	q.budgetTarget(id, 10_000, "2028-04-30")
	// 3334 + 3334 + 3332, clamped dates must not drift to March 29.
	goals := businessField[opJSON](t, q.planningReport(), "goals")
	playFields(t, goals, opBody{"required_kopecks": "3334"})
	causes := budgetGap(t, goals, "2028-04-30", "1", nil)
	if len(causes) != 1 {
		t.Fatalf("expected last contribution only, got %d causes", len(causes))
	}
	playFields(t, causes[0], opBody{"kind": "contribution", "name": "Ремонт", "amount_kopecks": "3332"})
}

func TestPlanningIndependentPrivacy(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(10_000, budgetStart+"T09:00:00Z", 0, budgetStart)
	id := q.newGoal("Резерв")
	other := *q
	other.open("second")
	other.newGoal("Резерв")
	body := opBody{"purchases": []opBody{trialPurchase(budgetStart, 100, id)}}
	anon := *q
	anon.token = ""
	anon.budgetReport("GET", "/planning", nil, 401)
	anon.budgetReport("POST", "/planning", body, 401)
	other.budgetReport("POST", "/planning", body, 404)
	q.goalCommand("archive", opBody{"goal_id": id}, 200)
	opCode(t, q.budgetReport("POST", "/planning", body, 409), "GOAL_ARCHIVED")
	other.budgetReport("POST", "/planning", body, 404)
}

func TestPlanningIndependentMixedSources(t *testing.T) {
	q := newOpQA(t, budgetStart)
	q.setup(1_000_501, budgetStart+"T09:00:00Z", 0, "2027-04-03")
	q.budgetPlan("2027-04-03", "INCOME", "Аванс", 500_000)
	id := q.newGoal("Резерв")
	q.fund(id, 1_000_000)
	q.budgetTarget(id, 1_000_000, "2027-05-01")
	// 501 kopecks must cover two evenings before payday, limiting additional
	// spending to 250 per day, even though the annual closing balance is high.
	out := q.tryPurchases(trialPurchase(budgetStart, 400, id), trialPurchase("2027-04-02", 502, nil))
	cash := businessField[opJSON](t, out, "cash")
	playFields(t, cash, opBody{"daily_kopecks": "250", "end_kopecks": "500501"})
	sim := businessField[opJSON](t, out, "simulation")
	budgetGap(t, sim, "2027-04-02", "1", "2027-04-03")
	playFields(t, sim, opBody{"safe_date": "2027-04-03", "safe_purchase_index": 1, "end_kopecks": "499999"})
	playFields(t, budgetGoal(t, businessField[opJSON](t, sim, "goals"), id), opBody{"required_kopecks": "400"})
	playFields(t, businessField[[]opJSON](t, sim, "runways")[0], opBody{"goal_id": id, "before_days": 366, "after_days": 366})
	q.capital(501, 1_000_000, 1_000_501)
}
