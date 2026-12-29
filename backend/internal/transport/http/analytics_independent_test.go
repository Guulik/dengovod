package httptransport_test

import (
	"reflect"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func (q *opQA) monthlyAnalytics(month string) opJSON {
	q.t.Helper()
	return q.budgetReport("GET", "/analytics?month="+month, nil, 200)
}

func TestAnalyticsIndependentMonthBoundary(t *testing.T) {
	const jan = "2027-01-31"
	q := newOpQA(t, jan)
	q.setup(10_000, jan+"T09:00:00Z", 1_000, "2027-02-02")
	p := opPlan(jan, "EXPENSE", 20_000)
	p["comment"], p["amount_min"], p["date_to"] = "Билеты", opMoney(10_000), "2027-02-02"
	q.send("create", opCreate(p, nil))
	q.budgetPlan("2027-01-30", "EXPENSE", "Отмена", 5_000)
	q.send("cancel", q.one("2027-01-30", "PLANNED", 5_000).command())
	// Close January at 90 RUB. The new anchor and payment share the
	// following midnight, in that order, and belong only to February.
	const midnight = "2027-01-31T21:00:00Z"
	q.at(midnight)
	q.anchor(5_000, midnight)
	q.send("confirm", rangePayment(q.one(jan, "PLANNED", 20_000), midnight, 15_000, nil, false))
	q.balance(-10_000)
	before := q.counts()
	previous := q.monthlyAnalytics("2027-01")
	playFields(t, previous, opBody{"days": 31, "expenses_kopecks": 0, "daily_kopecks": nil, "savings_percent": nil})
	playFields(t, businessField[opJSON](t, previous, "plan"), opBody{"expenses_kopecks": 20_000, "compared": 0, "accuracy_percent": nil})
	current := q.budgetReport("GET", "/analytics", nil, 200)
	playFields(t, current, opBody{"month": "2027-02", "days": 1, "expenses_kopecks": 15_000, "daily_kopecks": 15_000, "savings_percent": nil})
	playFields(t, businessField[opJSON](t, current, "plan"), opBody{"expenses_kopecks": 0, "matched": 1, "compared": 1, "accuracy_percent": "100.0"})
	trend := businessField[[]opJSON](t, current, "trend")
	if len(trend) != 6 {
		t.Fatalf("got %d trend points", len(trend))
	}
	playFields(t, trend[3], opBody{"month": "2026-12", "capital_kopecks": nil})
	playFields(t, trend[4], opBody{"month": "2027-01", "capital_kopecks": 9_000, "expenses_kopecks": 0})
	playFields(t, trend[5], opBody{"month": "2027-02", "capital_kopecks": -10_000, "expenses_kopecks": 15_000})
	q.unchanged(before)
	q.send("unconfirm", q.one("2027-02-01", "CONFIRMED", 15_000).command())
	playFields(t, q.monthlyAnalytics("2027-02"), opBody{"expenses_kopecks": 0, "largest": []any{}})
	// One kopeck beyond the maximum on the inclusive last day is not a match.
	q.at("2027-02-02T10:00:00Z")
	q.send("confirm", rangePayment(q.one(jan, "PLANNED", 20_000), "2027-02-02T09:00:00Z", 20_001, nil, false))
	corrected := q.monthlyAnalytics("2027-02")
	playFields(t, corrected, opBody{"expenses_kopecks": 20_001, "daily_kopecks": 10_001})
	playFields(t, businessField[opJSON](t, corrected, "plan"), opBody{"matched": 0, "compared": 1, "accuracy_percent": "0.0"})
}

func TestAnalyticsIndependentSources(t *testing.T) {
	const day = "2027-02-02"
	q := newOpQA(t, day)
	q.setup(0, "2027-02-01T09:00:00Z", 0, day)
	q.send("create", opCreate(opPlan("2027-02-01", "INCOME", 10_000), opFact("2027-02-01T10:00:00Z", false)))
	id := q.newGoal("Поездки")
	q.fund(id, 4_000)
	p := goalExpense(day, 1_000, id)
	p["comment"] = "Проезд"
	cats := q.call("GET", "/categories?kind=EXPENSE", nil, 200)
	for _, c := range businessField[[]opJSON](t, cats, "categories") {
		if businessField[string](t, c, "name") == "Транспорт" {
			p["category_id"] = businessField[string](t, c, "id")
		}
	}
	if p["category_id"] == nil {
		t.Fatal("missing transport category")
	}
	fact := opFact(day+"T12:00:00Z", false)
	fact["goal_id"] = id
	q.send("create", awareGoalCommand(opCreate(p, fact)))
	free := opFact(day+"T11:00:00Z", true)
	free["goal_id"] = nil
	q.send("create", awareGoalCommand(opCreate(goalExpense(day, 500, nil), free)))
	q.send("create", awareGoalCommand(opCreate(goalExpense("2027-02-28", 7_000, id), nil)))
	q.capital(5_500, 3_000, 8_500)
	before, state := q.counts(), q.goalState()
	report := q.monthlyAnalytics("2027-02")
	playFields(t, report, opBody{"income_kopecks": 10_000, "expenses_kopecks": 1_500, "surplus_kopecks": 8_500, "savings_percent": "85.0", "daily_kopecks": 750})
	playFields(t, businessField[opJSON](t, report, "plan"), opBody{"expenses_kopecks": 8_500, "income_kopecks": 10_000, "compared": 2, "matched": 2})
	categories := businessField[[]opJSON](t, report, "categories")
	top := businessField[[]opJSON](t, report, "largest")
	if len(categories) != 2 || len(top) != 2 {
		t.Fatal("expected exactly two purchases in two categories")
	}
	playFields(t, categories[0], opBody{"name": "Транспорт", "amount_kopecks": 1_000, "percent": "66.7"})
	playFields(t, categories[1], opBody{"amount_kopecks": 500, "percent": "33.3"})
	playFields(t, top[0], opBody{"comment": "Проезд", "amount_kopecks": 1_000, "date": day})
	trend := businessField[[]opJSON](t, report, "trend")
	playFields(t, trend[len(trend)-1], opBody{"in_goals_kopecks": 3_000, "capital_kopecks": 8_500})
	q.reopen()
	q.unchanged(before)
	if !reflect.DeepEqual(state, q.goalState()) || !reflect.DeepEqual(report, q.monthlyAnalytics("2027-02")) {
		t.Fatal("analytics or financial snapshot changed after reopening")
	}
}

func TestAnalyticsIndependentScope(t *testing.T) {
	q := newOpQA(t, "2027-01-02")
	q.send("create", opCreate(opPlan("2027-01-01", "EXPENSE", 100), opFact("2027-01-01T11:00:00Z", false)))
	anon := *q
	anon.token = ""
	anon.budgetReport("GET", "/analytics", nil, 401)
	other := *q
	other.open("second")
	empty := other.monthlyAnalytics("2027-01")
	playFields(t, empty, opBody{"income_kopecks": 0, "expenses_kopecks": 0, "daily_kopecks": nil, "savings_percent": nil, "categories": []any{}, "largest": []any{}})
	for _, query := range []string{"month=2027-02", "month=2027-00", "month=2027-01&month=2027-01", "month=2027-01&owner=other"} {
		q.budgetReport("GET", "/analytics?"+query, nil, 400)
	}
	playFields(t, q.monthlyAnalytics("2027-01"), opBody{"expenses_kopecks": 100, "daily_kopecks": 50})
}

func TestAnalyticsIndependentOverflow(t *testing.T) {
	q := newOpQA(t, "2027-01-02")
	q.setup(1, "2027-01-01T09:00:00Z", 0, "2027-01-02")
	q.send("create", opCreate(opPlan("2027-01-01", "EXPENSE", domain.MaxMoney), opFact("2027-01-01T10:00:00Z", false)))
	q.send("create", opCreate(opPlan("2027-01-02", "EXPENSE", 1), opFact("2027-01-02T10:00:00Z", false)))
	q.balance(-domain.MaxMoney)
	before := q.counts()
	out := q.budgetReport("GET", "/analytics?month=2027-01", nil, 409)
	opCode(t, out, "CALCULATION_OVERFLOW")
	if out["trend"] != nil || out["expenses_kopecks"] != nil {
		t.Fatal("partial analytics on overflow")
	}
	q.unchanged(before)
}

func TestAnalyticsIndependentHistoryAndRanking(t *testing.T) {
	q := newOpQA(t, goalNext)
	q.setup(50_000, goalDay+"T00:00:00Z", 0, goalNext)
	// Imported fact with no available plan. It still contributes to cash,
	// categories and ranking, but it cannot count as a miss.
	old := q.oldRule(domain.EventKindExpense, 6_000, goalDay, "")
	q.oldStatus(old, goalDay, domain.OccurrenceConfirmed)
	if err := q.store.DeleteEvent(t.Context(), q.owner, old.ID); err != nil {
		t.Fatal(err)
	}
	q.reopen()
	for _, n := range []int64{4_000, 1_000, 5_000, 3_000, 2_000} {
		q.send("create", opCreate(opPlan(goalNext, "EXPENSE", n), opFact(goalNext+"T09:00:00Z", false)))
	}
	report := q.monthlyAnalytics("2026-07")
	playFields(t, report, opBody{"expenses_kopecks": 21_000, "surplus_kopecks": -21_000, "savings_percent": nil})
	playFields(t, businessField[opJSON](t, report, "plan"), opBody{"expenses_kopecks": 15_000, "without_plan": 1, "matched": 5, "compared": 5, "accuracy_percent": "100.0"})
	top := businessField[[]opJSON](t, report, "largest")
	if len(top) != 5 {
		t.Fatalf("expected 5 largest, got %d", len(top))
	}
	for i, amount := range []int{6000, 5000, 4000, 3000, 2000} {
		playFields(t, top[i], opBody{"amount_kopecks": amount})
	}
	q.send("delete", q.one(goalDay, "CONFIRMED", 6_000).command())
	after := q.monthlyAnalytics("2026-07")
	playFields(t, after, opBody{"expenses_kopecks": 15_000})
	playFields(t, businessField[opJSON](t, after, "plan"), opBody{"without_plan": 0, "compared": 5})
	q.balance(35_000)
}
