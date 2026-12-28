package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

func postCalendarCushion(t *testing.T, router http.Handler, token, body string, status int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/calculators/cushion/calendar", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected %d and no-store, got %d %q: %s", status, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if status != http.StatusOK {
		if len(got) != 1 || got["error"] == nil {
			t.Fatal("unexpected data returned with error")
		}
		for _, marker := range []string{"private", "1234567", "9007199254740992", "2027-07-11", "2026-07-09", "2026-02-30"} {
			if strings.Contains(rec.Body.String(), marker) {
				t.Fatal("invalid input reflected in response")
			}
		}
	}
	return got
}

func TestCalendarCushionHTTP(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "cushion-calendar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	now := time.Date(2026, 7, 9, 21, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	ctx := t.Context()
	owner, token, err := app.Login(ctx, "synthetic-calendar")
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := app.Login(ctx, "synthetic-empty")
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.UpdateSettings(ctx, domain.UserSettings{UserID: owner.ID, BaseDayCost: domain.Rub(100_000), HorizonPolicy: domain.HorizonNextIncome})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.SetAnchor(ctx, owner.ID, 9_000_000, now); err != nil {
		t.Fatal(err)
	}
	for _, plan := range []struct {
		kind   domain.EventKind
		amount int64
		day    int
		name   string
	}{
		{domain.EventKindIncome, 500_000, 3, "Зарплата"},
		{domain.EventKindExpense, 600_000, 5, "Аренда"},
	} {
		_, err = app.CreateEvent(ctx, domain.FinancialEvent{
			UserID: owner.ID, Kind: plan.kind, Necessity: domain.NecessityRequired, Comment: plan.name, Amount: domain.Rub(plan.amount),
			Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: domain.DateFromTime(now).AddDays(plan.day - 1)},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	router := NewRouter(app)
	snapshot := func() domain.FinancialSnapshot {
		t.Helper()
		got, err := store.FinancialSnapshot(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := snapshot()
	summary, err := app.Forecast(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	const example = `{"reserve_kopecks":1000000,"target_days":7}`
	var want map[string]any
	if err := json.Unmarshal([]byte(`{
		"today":"2026-07-10","through":"2027-07-10","target_days":7,"scenario":null,
		"base":{
			"full_days":4,"lower_bound":false,"no_expenses":false,"shortfall_date":"2026-07-14",
			"deficit_kopecks":"100000","daily_kopecks":"500000","required_kopecks":"600000","purchase_kopecks":"0",
			"payments":[{"name":"Аренда","amount_kopecks":"600000"}],
			"current_milestone":null,"next_milestone":7,"remaining_kopecks":"300000",
			"target_kopecks":"1300000","target_remaining_kopecks":"300000"
		}
	}`), &want); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got := postCalendarCushion(t, router, token, example, http.StatusOK)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("calendar contract: %+v", got)
		}
	}
	got := postCalendarCushion(t, router, token, `{"reserve_kopecks":1000000,"target_days":7,"scenario":{"reserve_kopecks":1600000,"purchase":{"date":"2026-07-11","amount_kopecks":300000}}}`, http.StatusOK)
	s := got["scenario"].(map[string]any)
	if !reflect.DeepEqual(got["base"], want["base"]) || s["full_days"] != 7.0 || s["shortfall_date"] != "2026-07-17" ||
		s["target_remaining_kopecks"] != "0" || s["purchase_kopecks"] != "300000" || s["target_kopecks"] != "1600000" ||
		!reflect.DeepEqual(s["payments"], []any{}) {
		t.Fatalf("scenario changed base or counted purchase twice: %+v", got)
	}
	got = postCalendarCushion(t, router, other, `{"reserve_kopecks":0,"scenario":{"purchase":{"date":"2026-07-10","amount_kopecks":1}}}`, http.StatusOK)
	base := got["base"].(map[string]any)
	s = got["scenario"].(map[string]any)
	if got["target_days"] != 90.0 || base["lower_bound"] != true || base["no_expenses"] != true || base["full_days"] != 366.0 ||
		base["shortfall_date"] != nil || base["deficit_kopecks"] != nil || base["next_milestone"] != nil ||
		base["remaining_kopecks"] != nil || !reflect.DeepEqual(base["payments"], []any{}) ||
		s["full_days"] != 0.0 || s["deficit_kopecks"] != "1" || s["shortfall_date"] != "2026-07-10" {
		t.Fatalf("unexpected result for separate profile without anchor: %+v", got)
	}
	postCalendarCushion(t, router, token, `{"reserve_kopecks":0,"scenario":{"reserve_kopecks":9007199254740991}}`, http.StatusOK)
	postCalendarCushion(t, router, token, `{"reserve_kopecks":0,"scenario":{}}`, http.StatusBadRequest)
	after, err := app.Forecast(ctx, owner.ID)
	if err != nil || !reflect.DeepEqual(summary, after) || !reflect.DeepEqual(before, snapshot()) {
		t.Fatalf("forecast or ledger changed after calculation: %v", err)
	}
}

func TestCalendarCushionRejectsInvalidHTTP(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "validation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	app.Now = func() time.Time { return time.Date(2026, 7, 10, 0, 0, 0, 0, domain.Moscow) }
	_, token, err := app.Login(t.Context(), "synthetic-validation")
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(app)
	const valid = `{"reserve_kopecks":1234567}`
	for _, missing := range []string{"", "private", uuid.NewString()} {
		postCalendarCushion(t, router, missing, valid, http.StatusUnauthorized)
	}
	bad := func(body string) {
		t.Helper()
		postCalendarCushion(t, router, token, body, http.StatusBadRequest)
	}
	for _, body := range []string{
		"", "null", "[]", "{}", "{", valid + "{}", valid + strings.Repeat(" ", 1<<20), valid + "\xff",
		`{"RESERVE_KOPECKS":1234567}`, `{"reserve_kopecks":1,"reserve_kopecks":2}`,
		`{"reserve_kopecks":1,"target_days":1,"target_days":1}`,
		`{"reserve_kopecks":1,"user_id":"private"}`,
		`{"reserve_kopecks":1,"scenario":null}`, `{"reserve_kopecks":1,"scenario":{}}`,
		`{"reserve_kopecks":1,"scenario":{"reserve_kopecks":1,"private":1}}`,
		`{"reserve_kopecks":1,"scenario":{"reserve_kopecks":1,"reserve_kopecks":1}}`,
		`{"reserve_kopecks":1,"scenario":{"purchase":null}}`,
		`{"reserve_kopecks":1,"scenario":{"purchase":{"date":"2026-07-10"}}}`,
		`{"reserve_kopecks":1,"scenario":{"purchase":{"amount_kopecks":1}}}`,
		`{"reserve_kopecks":1,"scenario":{"purchase":{"date":"2026-07-10","amount_kopecks":1,"amount_kopecks":2}}}`,
		`{"reserve_kopecks":1,"scenario":{"purchase":{"date":"2026-07-10","amount_kopecks":1,"private":false}}}`,
	} {
		bad(body)
	}
	for _, v := range []string{"null", "true", "[]", `"1234567"`, "-1234567", "1234567.1", "1e0", "9007199254740992", "9223372036854775808"} {
		bad(`{"reserve_kopecks":` + v + `}`)
		bad(`{"reserve_kopecks":0,"target_days":` + v + `}`)
		bad(`{"reserve_kopecks":0,"scenario":{"reserve_kopecks":` + v + `}}`)
		bad(`{"reserve_kopecks":0,"scenario":{"purchase":{"date":"2026-07-10","amount_kopecks":` + v + `}}}`)
	}
	for _, v := range []string{"0", "367"} {
		bad(`{"reserve_kopecks":0,"target_days":` + v + `}`)
	}
	bad(`{"reserve_kopecks":0,"scenario":{"purchase":{"date":"2026-07-10","amount_kopecks":0}}}`)
	for _, v := range []string{"2026-02-30", "2026-07-09", "2027-07-11", "2026-07-10T00:00:00Z"} {
		bad(`{"reserve_kopecks":0,"scenario":{"purchase":{"date":"` + v + `","amount_kopecks":1}}}`)
	}
}
