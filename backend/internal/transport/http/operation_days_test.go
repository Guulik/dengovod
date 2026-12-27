package httptransport_test

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

func newOperationDaysAPI(t *testing.T) businessAPI {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "calendar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	app := service.New(db)
	now := time.Date(2026, 7, 11, 10, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	return businessAPI{t: t, router: httptransport.NewRouter(app), now: &now}
}

func TestOperationDaysAuthAndRange(t *testing.T) {
	api := newOperationDaysAPI(t)
	token := api.login("calendar-range")
	const last = "from=9998-12-31&to=9999-12-31"
	const path = "/calendar?view=operations&"
	api.call("GET", path+last, "", nil, 401)
	api.call("GET", path+last, uuid.NewString(), nil, 401)
	for _, target := range []string{
		"/calendar?" + last, path + "from=9998-12-30&to=9999-12-31",
		path + "from=2026-07-12&to=2026-07-11", path + "from=0000-01-01&to=0001-01-01",
		path + "from=2026-02-29&to=2026-03-01", path + "from=2026-07-11",
		"/calendar?view=unknown&from=2026-07-11&to=2026-07-11", path + last + "&view=operations",
	} {
		result := api.call("GET", target, token, nil, 400)
		issue := businessField[map[string]json.RawMessage](t, result, "error")
		if businessField[string](t, issue, "code") != "VALIDATION_ERROR" {
			t.Fatalf("wrong error for %s: %s", target, issue)
		}
	}
	response := api.call("GET", path+last, token, nil, 200)
	days := businessField[[]map[string]json.RawMessage](t, response, "days")
	if len(days) != 366 || string(days[0]["date"]) != `"9998-12-31"` || string(days[365]["date"]) != `"9999-12-31"` {
		t.Fatal("last inclusive 366-day window not preserved")
	}
	api.call("GET", path+"from=0001-01-01&to=0001-01-01", token, nil, 200)
}

func TestOperationDaysFarPlanReturnsToForecast(t *testing.T) {
	api := newOperationDaysAPI(t)
	owner, other := api.login("far-owner"), api.login("far-other")
	api.anchor(owner, 1000, "2026-07-11T05:00:00Z")
	api.settings(owner, 17, "CUSTOM_DATE", "2026-07-11")
	const today, last = "2026-07-11", "9999-12-31"
	type row = map[string]json.RawMessage
	read := func(token, date string, cost int64) []row {
		t.Helper()
		response := api.call("GET", "/calendar?view=operations&from="+date+"&to="+date, token, nil, 200)
		version := businessField[string](t, response, "version")
		days := businessField[[]row](t, response, "days")
		if len(response) != 3 || version == "" || string(response["summary"]) != "null" || len(days) != 1 ||
			len(days[0]) != 3 || businessField[string](t, days[0], "date") != date {
			t.Fatalf("unexpected operations-only response %s", response)
		}
		businessMoney(t, days[0], "day_cost", cost)
		events := businessField[[]row](t, days[0], "events")
		if events == nil {
			t.Fatal("events must be an array")
		}
		for _, entry := range events {
			if businessField[string](t, entry, "version") != version {
				t.Fatal("entry revision differs from its snapshot")
			}
		}
		return events
	}
	plan := map[string]any{
		"date": today, "kind": "EXPENSE", "necessity": "REQUIRED",
		"amount": map[string]any{"amount": 120, "currency": "RUB"}, "category_id": nil, "comment": "far plan",
	}
	receipt := api.call("POST", "/operations/create", owner, map[string]any{"command_id": uuid.NewString(), "plan": plan}, 200)
	id := businessField[string](t, receipt, "operation_id")
	move := func(source row, date string) row {
		t.Helper()
		plan["date"] = date
		return api.call("POST", "/operations/edit", owner, map[string]any{
			"command_id": uuid.NewString(), "operation_id": businessField[string](t, source, "operation_id"),
			"expected_version": businessField[string](t, source, "version"), "plan": plan,
		}, 200)
	}
	moved := move(receipt, last)
	if len(read(other, last, 0)) != 0 || len(read(owner, today, 17)) != 0 {
		t.Fatal("moved plan leaked across owners or remained on the original date")
	}
	distant := read(owner, last, 17)
	if len(distant) != 1 || businessField[string](t, distant[0], "operation_id") != id ||
		businessField[string](t, distant[0], "occurrence_date") != today || businessField[string](t, distant[0], "scheduled_date") != last ||
		businessField[string](t, distant[0], "version") != businessField[string](t, moved, "version") {
		t.Fatalf("wrong far plan %s", distant)
	}
	businessMoney(t, distant[0], "amount", 120)
	move(distant[0], today)
	if len(read(owner, last, 17)) != 0 {
		t.Fatal("plan remained at the far date after moving it back")
	}
	full := api.days(owner, today, today)[0]
	if !reflect.DeepEqual(read(owner, today, 17), businessField[[]row](t, full, "events")) {
		t.Fatal("calendar views disagree about the returned operation")
	}
	businessMoney(t, full, "expected_balance", 863)
}
