package httptransport

import (
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

func TestCalendarCushionGoalAndScenario(t *testing.T) {
	ctx := t.Context()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "goal-reserve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	now := time.Date(2026, 7, 9, 21, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	owner, token, err := app.Login(ctx, "selected-goal")
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := app.Login(ctx, "other-owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.UpdateSettings(ctx, domain.UserSettings{UserID: owner.ID, BaseDayCost: domain.Rub(1000), HorizonPolicy: domain.HorizonNextIncome}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetAnchor(ctx, owner.ID, 100000, now); err != nil {
		t.Fatal(err)
	}
	command := func(cmd savings.Command) uuid.UUID {
		t.Helper()
		state, err := store.SavingsState(ctx, owner.ID, app.Now)
		if err != nil {
			t.Fatal(err)
		}
		cmd.ID, cmd.ExpectedVersion = uuid.New(), state.Version
		receipt, err := app.ApplySavings(ctx, owner.ID, cmd)
		if err != nil {
			t.Fatal(err)
		}
		return receipt.CreatedGoalID
	}
	create := func(name string) uuid.UUID { return command(savings.Command{Kind: savings.KindCreate, Name: name}) }
	a, b := create("Без особого имени"), create("Подушка")
	zero, archived, negative := create("Ноль"), create("Архив"), create("Минус")
	command(savings.Command{Kind: savings.KindArchive, GoalID: archived})
	command(savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 3400}, {GoalID: b, Amount: 9999}}})
	command(savings.Command{Kind: savings.KindMove, FromGoalID: negative, ToGoalID: b, Amount: 1})
	add := func(name string, goal uuid.UUID, amount int64, day int, fact *domain.OperationFact) {
		t.Helper()
		_, err := app.ExecuteOperation(ctx, owner.ID, domain.OperationCommand{
			Action: "create", CommandID: uuid.New(), FundingAware: true,
			Plan: &domain.OperationPlan{GoalID: goal, Date: domain.DateFromTime(now).AddDays(day), Amount: domain.Rub(amount),
				Kind: domain.EventKindExpense, Necessity: domain.NecessityRequired, Comment: name},
			Fact: fact,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The first payment already reduced A to 3000. Only the second
	// consumes today's day budget, leaving 800 of the 1000.
	add("Из цели", uuid.Nil, 400, 0, &domain.OperationFact{EffectiveAt: now, GoalID: a})
	add("Из свободных", a, 200, 0, &domain.OperationFact{EffectiveAt: now, CountsTowardDayBudget: true})
	add("Общий платёж", uuid.Nil, 900, 1, nil)
	add("Обязательство А", a, 700, 1, nil)
	add("Обязательство Б", b, 6000, 1, nil)
	snapshot := func() domain.FinancialSnapshot {
		t.Helper()
		snap, err := store.FinancialSnapshot(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	before := snapshot()
	router := NewRouter(app)
	body := func(id uuid.UUID) string { return fmt.Sprintf(`{"goal_id":"%s","target_days":2}`, id) }
	scenario := fmt.Sprintf(`{"goal_id":"%s","target_days":2,"scenario":{"reserve_kopecks":2800,"purchase":{"date":"2026-07-10","amount_kopecks":100}}}`, a)
	got := postCalendarCushion(t, router, token, scenario, http.StatusOK)
	base := got["base"].(map[string]any)
	model := got["scenario"].(map[string]any)
	if got["reserve_kopecks"] != "3000" || base["full_days"] != 1.0 || base["shortfall_date"] != "2026-07-11" ||
		base["daily_kopecks"] != "1800" || base["required_kopecks"] != "1600" || base["deficit_kopecks"] != "400" ||
		base["target_kopecks"] != "3400" || base["remaining_kopecks"] != "5400" || model["deficit_kopecks"] != "700" ||
		model["target_kopecks"] != "3500" || model["remaining_kopecks"] != "5700" {
		t.Fatalf("goal amount, obligations or scenario double counted: %+v", got)
	}
	for _, v := range []map[string]any{base, model} {
		payments := v["payments"].([]any)
		names := make(map[string]any)
		for _, item := range payments {
			p := item.(map[string]any)
			names[p["name"].(string)] = p["amount_kopecks"]
		}
		if len(payments) != 2 || !reflect.DeepEqual(names, map[string]any{"Общий платёж": "900", "Обязательство А": "700"}) {
			t.Fatalf("wrong causes: %+v", payments)
		}
	}
	manual := postCalendarCushion(t, router, token, `{"reserve_kopecks":3000,"target_days":2}`, 200)
	m := manual["base"].(map[string]any)
	if _, leaked := manual["reserve_kopecks"]; leaked || m["target_kopecks"] != "2700" || m["full_days"] != 2.0 || m["required_kopecks"] != "900" {
		t.Fatalf("manual estimate included goal plans: %+v", manual)
	}
	for id, want := range map[uuid.UUID]struct {
		reserve string
		days    int
	}{a: {"3000", 1}, b: {"10000", 3}, zero: {"0", 0}} {
		got := postCalendarCushion(t, router, token, body(id), 200)
		days, err := forecast.GoalRunway(ctx, before, now, id)
		if err != nil || days != want.days || got["reserve_kopecks"] != want.reserve || got["base"].(map[string]any)["full_days"] != float64(days) {
			t.Fatalf("challenge and calendar disagree: %+v, %d days, %v", got, days, err)
		}
	}
	for id, code := range map[uuid.UUID]string{archived: "GOAL_ARCHIVED", negative: "NEGATIVE_GOAL_BALANCE"} {
		got := postCalendarCushion(t, router, token, body(id), 409)
		if got["error"].(map[string]any)["code"] != code {
			t.Fatalf("wrong refusal: %+v", got)
		}
	}
	if days, err := forecast.GoalRunway(ctx, before, now, negative); err != nil || days != 0 {
		t.Fatalf("negative goal: %d days, %v", days, err)
	}
	missing := postCalendarCushion(t, router, token, body(uuid.New()), 404)
	foreign := postCalendarCushion(t, router, other, body(a), 404)
	if !reflect.DeepEqual(missing, foreign) || !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("leaked goal identity or changed ledger")
	}
	postCalendarCushion(t, router, "", body(a), 401)
	for _, raw := range []string{
		`{"goal_id":null}`, `{"goal_id":null,"reserve_kopecks":0}`, `{"goal_id":""}`, `{"goal_id":[]}`,
		`{"goal_id":"00000000-0000-0000-0000-000000000000","reserve_kopecks":0}`,
		`{"goal_id":"00000000-0000-0000-0000-000000000000"}`,
		fmt.Sprintf(`{"goal_id":"%s","goal_id":"%s"}`, a, b),
		fmt.Sprintf(`{"goal_id":"%s","reserve_kopecks":0}`, a),
		fmt.Sprintf(`{"goal_id":"%s","reserve_kopecks":null}`, a),
		fmt.Sprintf(`{"goal_id":"%s","scenario":{"reserve_kopecks":null}}`, a),
		fmt.Sprintf(`{"goal_id":"%s","scenario":{"goal_id":"%s"}}`, a, b),
	} {
		postCalendarCushion(t, router, token, raw, 400)
	}
}
