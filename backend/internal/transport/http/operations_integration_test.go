package httptransport_test

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

func TestOperationReceiptScopeAndCanonicalReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipts.sqlite")
	open := func() (businessAPI, *sqlite.Store) {
		t.Helper()
		store, err := sqlite.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		app := service.New(store)
		now := time.Date(2026, 7, 11, 10, 0, 0, 0, time.UTC)
		app.Now = func() time.Time { return now }
		return businessAPI{t: t, router: httptransport.NewRouter(app), now: &now}, store
	}
	api, db := open()
	owner, other := api.login("receipt-owner"), api.login("receipt-neighbor")
	for _, token := range []string{owner, other} {
		api.anchor(token, 1_000, "2026-07-11T05:00:00Z")
	}
	fact := map[string]any{"effective_at": "2026-07-11T12:00:00+03:00"}
	create := map[string]any{
		"command_id": uuid.NewString(),
		"plan": map[string]any{
			"kind": "EXPENSE", "necessity": "REQUIRED", "amount": map[string]any{"amount": 123, "currency": "RUB"},
			"date": "2026-07-11", "category_id": nil, "comment": "synthetic",
		},
		"fact": fact,
	}
	receipt := api.call("POST", "/operations/create", owner, create, 200)
	id := businessField[string](t, receipt, "operation_id")
	version := businessField[string](t, receipt, "version")
	if id == "" || version == "" || businessField[bool](t, receipt, "plan_restored") || len(receipt) != 3 {
		t.Fatalf("invalid create receipt: %s", receipt)
	}
	neighbor := api.call("POST", "/operations/create", other, create, 200)
	if businessField[string](t, neighbor, "operation_id") == id {
		t.Fatal("same command ID returned another owner's receipt")
	}
	undo := map[string]any{"command_id": uuid.NewString(), "operation_id": id, "expected_version": version}
	api.call("POST", "/operations/unconfirm", other, undo, 404)
	api.balance(owner, 877)
	api.balance(other, 877)
	restored := api.call("POST", "/operations/unconfirm", owner, undo, 200)
	if !businessField[bool](t, restored, "plan_restored") {
		t.Fatal("undo did not restore the plan")
	}
	api.call("POST", "/operations/delete", owner, undo, 409)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	api, _ = open()
	// Equivalent offsets and an omitted false flag describe the same command.
	fact["effective_at"] = "2026-07-11T09:00:00Z"
	fact["counts_toward_day_budget"] = false
	replay := api.call("POST", "/operations/create", owner, create, 200)
	if !reflect.DeepEqual(replay, receipt) {
		t.Fatal("create retry returned a new operation or version")
	}
	fact["counts_toward_day_budget"] = true
	api.call("POST", "/operations/create", owner, create, 409)
	api.balance(owner, 1_000)
	api.balance(other, 877)
	calendar := api.call("GET", "/calendar?from=2026-07-11&to=2026-07-11", owner, nil, 200)
	type row = map[string]json.RawMessage
	days := businessField[[]row](t, calendar, "days")
	events := businessField[[]row](t, days[0], "events")
	current := businessField[string](t, restored, "version")
	if len(events) != 1 || businessField[string](t, events[0], "operation_id") != id ||
		businessField[string](t, events[0], "status") != "PLANNED" ||
		!businessField[bool](t, events[0], "plan_available") ||
		businessField[string](t, events[0], "version") != current || businessField[string](t, calendar, "version") != current {
		t.Fatal("retry changed the restored plan or its calendar revision")
	}
}

// Seed a pre-transition rule directly, then exercise only the real HTTP router.
// The rule still exists but no longer produces the first two dates.
func TestOperationPlanAvailabilityAfterRuleChange(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "changed-rule.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := service.New(db)
	now := time.Date(2026, 7, 11, 10, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	owner, token, err := app.Login(t.Context(), "changed-rule")
	if err != nil {
		t.Fatal(err)
	}
	date := domain.DateFromTime(now)
	interval := 1
	rule, err := app.CreateEvent(t.Context(), domain.FinancialEvent{
		UserID: owner.ID, Kind: domain.EventKindExpense, Amount: domain.Rub(100),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceEveryNDays, StartDate: date, IntervalDays: &interval},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, status := range []domain.OccurrenceStatus{domain.OccurrenceConfirmed, domain.OccurrenceCancelled} {
		if _, err := app.ChangeOccurrence(t.Context(), owner.ID, rule.ID, date.AddDays(i), domain.OccurrenceChange{Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	rule.Recurrence.StartDate = date.AddDays(2)
	if _, err := app.UpdateEvent(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	api := businessAPI{t: t, router: httptransport.NewRouter(app), now: &now}
	days := api.days(token, "2026-07-11", "2026-07-13")
	for i, status := range []string{"CONFIRMED", "CANCELLED", "PLANNED"} {
		rows := businessField[[]map[string]json.RawMessage](t, days[i], "events")
		if len(rows) != 1 || businessField[string](t, rows[0], "status") != status ||
			businessField[bool](t, rows[0], "series_deleted") || string(rows[0]["plan_available"]) != []string{"false", "false", "true"}[i] {
			t.Fatalf("day %d: wrong plan availability after rule change: %s", i, rows)
		}
	}
}
