package httptransport_test

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPlanningStrictPurchases(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("planning")}
	id := api.create("A")
	api.command("archive", savingsBody{"goal_id": id}, 200)
	api.command("reconcile", savingsBody{"amount": 1000}, 200)
	before := api.state()
	const row = `{"date":"2026-07-11","amount_kopecks":100,"goal_id":null}`
	call := func(method, token, body string, status int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/planning", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		api.router.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("wanted private %d, got %d", status, w.Code)
		}
	}
	call("GET", "", "", 401)
	call("POST", "", "{", 401)
	call("GET", api.token, "", 200)
	post := func(rows string, status int) {
		t.Helper()
		call("POST", api.token, `{"purchases":[`+rows+`]}`, status)
	}
	for _, field := range []string{"0", "-1", "null", "1.5", "9007199254740992", `"1"`} {
		post(strings.Replace(row, "100", field, 1), 400)
	}
	for _, bad := range []string{"", "null", "{}", strings.Replace(row, `,"goal_id":null`, "", 1), strings.Replace(row, "2026-07-11", "2026-07-10", 1),
		strings.Replace(row, "2026-07-11", "2027-07-12", 1), strings.Replace(row, "null", `null,"goal_id":null`, 1),
		strings.Replace(row, "null", `null,"extra":0`, 1), strings.Repeat(row+",", 20) + row} {
		post(bad, 400)
	}
	valid := `{"purchases":[` + row + `]}`
	for _, bad := range []string{valid + "{}", valid + strings.Repeat(" ", 1<<20), strings.Replace(valid, "[", `[],"purchases":[`, 1)} {
		call("POST", api.token, bad, 400)
	}
	post(strings.Replace(row, "null", `"`+uuid.NewString()+`"`, 1), 404)
	post(strings.Replace(row, "null", `"`+id+`"`, 1), 409)
	post(strings.Repeat(row+",", 19)+row, 200)
	if !reflect.DeepEqual(before, api.state()) {
		t.Fatal("simulation changed state")
	}
}
