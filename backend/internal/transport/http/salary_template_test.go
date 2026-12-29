package httptransport_test

import (
	"fmt"
	"github.com/google/uuid"
	"testing"
)

func TestSalaryTemplateLatestActiveOwn(t *testing.T) {
	base := newOperationDaysAPI(t)
	api := savingsAPI{base, base.login("Salary")}
	goal, second := api.create("House"), api.create("Car")
	api.create("Unplanned")
	const path = "/savings/salary-template"
	api.call("GET", path, "", nil, 401)
	check := func(token, want string) {
		t.Helper()
		got := api.call("GET", path, token, nil, 200)
		if len(got) != 1 || string(got["lines"]) != want {
			t.Fatalf("template: %s want %s", got["lines"], want)
		}
	}
	set := func(id, seq string, amount any) {
		t.Helper()
		api.call("POST", planPath, api.token, savingsBody{"command_id": uuid.NewString(), "goal_id": id, "expected_sequence": seq, "monthly_kopecks": amount, "deadline": nil}, 200)
	}
	check(api.token, "[]")
	set(goal, "0", 100)
	set(second, "0", 230)
	set(second, "1", nil)
	set(goal, "1", 123)
	want := fmt.Sprintf(`[{"amount":123,"goal_id":"%s"}]`, goal)
	check(api.token, want)
	check(base.login("AnotherSalary"), "[]")
	api.command("archive", savingsBody{"goal_id": goal}, 200)
	check(api.token, "[]")
	api.command("restore", savingsBody{"goal_id": goal}, 200)
	check(api.token, want)
}
