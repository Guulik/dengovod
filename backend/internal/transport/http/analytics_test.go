package httptransport_test

import (
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAnalyticsArchivedGoalPreservesHistoricalMonth(t *testing.T) {
	base := newOperationDaysAPI(t)
	*base.now = time.Date(2026, 7, 31, 20, 59, 59, 0, time.UTC)
	api := savingsAPI{base, base.login("report-archive")}
	api.command("reconcile", savingsBody{"amount": 500_000}, 200)
	id := api.create("Путешествия")
	api.command("allocate", savingsBody{"lines": []savingsBody{{"goal_id": id, "amount": 300_000}}}, 200)
	plan := rangePlan()
	plan["goal_id"] = id
	created := api.call("POST", "/operations/create", api.token, savingsBody{"command_id": uuid.NewString(), "funding_aware": true, "plan": plan}, 200)
	*api.now = api.now.Add(time.Second)
	api.call("POST", "/operations/confirm", api.token, savingsBody{
		"command_id": uuid.NewString(), "funding_aware": true,
		"operation_id":     businessField[string](t, created, "operation_id"),
		"expected_version": businessField[string](t, api.state(), "revision"),
		"fact":             savingsBody{"goal_id": id, "effective_at": api.now.UTC().Format(time.RFC3339), "amount": rangePrice(150_000)},
	}, 200)
	api.command("return", savingsBody{"goal_id": id, "amount": 150_000}, 200)
	api.command("archive", savingsBody{"goal_id": id}, 200)
	before := api.state()
	august := api.call("GET", "/analytics", api.token, nil, 200)
	july := api.call("GET", "/analytics?month=2026-07", api.token, nil, 200)
	if !reflect.DeepEqual(before, api.state()) {
		t.Fatal("report mutated financial state")
	}
	rows := businessField[[]savingsRow](t, august, "trend")
	if len(rows) != 6 || !reflect.DeepEqual(rows[4], businessField[[]savingsRow](t, july, "trend")[5]) {
		t.Fatal("historical values disagree between reports")
	}
	for _, check := range []struct {
		row                      savingsRow
		goals, capital, expenses int64
	}{
		{rows[4], 300_000, 500_000, 0}, {rows[5], 0, 350_000, 150_000},
	} {
		if businessField[int64](t, check.row, "in_goals_kopecks") != check.goals ||
			businessField[int64](t, check.row, "capital_kopecks") != check.capital ||
			businessField[int64](t, check.row, "expenses_kopecks") != check.expenses {
			t.Fatalf("wrong archived goal history %s", check.row)
		}
	}
	if string(august["month"]) != `"2026-08"` || string(august["income_kopecks"]) != "0" ||
		string(july["daily_kopecks"]) != "null" || string(august["daily_kopecks"]) != "150000" ||
		string(businessField[savingsRow](t, july, "plan")["expenses_kopecks"]) != "180000" {
		t.Fatal("range or internal transfers were treated as payments")
	}
}

func TestAnalyticsQueryPrivacyAndNoStore(t *testing.T) {
	api := newOperationDaysAPI(t)
	owner := api.login("report-query")
	for _, suffix := range []string{"?month=", "?month=2026-07&month=", "?month=%zz", "?month=2026-07&user_id=x", "?user_id=x", "?month=2026-08"} {
		savingsError(t, api.call("GET", "/analytics"+suffix, owner, nil, 400), "VALIDATION_ERROR")
	}
	for token, status := range map[string]int{"": 401, uuid.NewString(): 401, owner: 200} {
		req := httptest.NewRequest("GET", "/api/v1/analytics", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		api.router.ServeHTTP(res, req)
		if res.Code != status || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d cache %s", res.Code, res.Header().Get("Cache-Control"))
		}
	}
}
