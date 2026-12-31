package httptransport_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// Observe the legacy implementation only. The response codes and balances
// after DELETE are observations, not requirements for DV-13.
func TestDV13ObserveLegacy(t *testing.T) {
	for _, tc := range []struct {
		name            string
		cost            int64
		marked, between bool
	}{
		{"plain", 0, false, false}, {"day_budget", 100000, true, false}, {"between_anchors", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const d1 = "2026-07-10"
			const d2 = "2026-07-11"
			const last = "2026-07-13"
			now := time.Date(2026, 7, 10, 9, 0, 0, 0, time.UTC)
			file := filepath.Join(t.TempDir(), "dv13.sqlite")
			api, store := persistentBusinessAPI(t, file, &now)
			token := api.login("dv13-synthetic")
			other := api.login("other-synthetic")
			api.settings(token, tc.cost, "CUSTOM_DATE", last)
			api.anchor(token, 1000000, "2026-07-10T08:00:00Z")
			body := businessEvent(60000, d1)
			body["recurrence"] = map[string]any{"type": "EVERY_N_DAYS", "interval_days": 1, "start_date": d1}
			created := api.call("POST", "/events", token, body, 201)
			id := businessField[string](t, created, "id")
			path := "/events/" + id
			for _, day := range []string{d1, d2} {
				if day == d2 {
					api.at(d2 + "T09:00:00Z")
					if tc.between {
						api.anchor(token, 700000, d2+"T08:00:00Z")
					}
				}
				api.occurrence(token, id, day, map[string]any{"status": "CONFIRMED", "counts_toward_day_budget": tc.marked}, 200)
			}
			type obj = map[string]json.RawMessage
			amount := func(o obj, key string) int64 { return businessField[int64](t, businessField[obj](t, o, key), "amount") }
			observe := func(stage string) {
				bal := api.call("GET", "/balance", token, nil, 200)
				forecast := api.call("GET", "/forecast", token, nil, 200)
				listed := api.call("GET", "/events", token, nil, 200)
				days := api.days(token, d1, last)
				var dates, states []string
				var values, evenings []int64
				var deleted, marked []bool
				for _, day := range days {
					evenings = append(evenings, amount(day, "expected_balance"))
					for _, item := range businessField[[]obj](t, day, "events") {
						if businessField[string](t, item, "event_id") != id {
							t.Fatal("unexpected event")
						}
						dates = append(dates, businessField[string](t, item, "occurrence_date"))
						states = append(states, businessField[string](t, item, "status"))
						values = append(values, amount(item, "amount"))
						deleted = append(deleted, businessField[bool](t, item, "series_deleted"))
						marked = append(marked, businessField[bool](t, item, "counts_toward_day_budget"))
					}
				}
				db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var facts, sum, soft, undos int64
				err = db.QueryRowContext(t.Context(), `SELECT count(*),coalesce(sum(amount),0),
    (SELECT deleted_at IS NOT NULL FROM financial_events WHERE id=?1),
    (SELECT count(*) FROM occurrence_unconfirmations WHERE event_id=?1)
    FROM occurrence_states WHERE event_id=?1 AND status='CONFIRMED'`, id).Scan(&facts, &sum, &soft, &undos)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s kopecks: anchor=%d current=%d forecast_current=%d required=%d reserve=%d life=%d evenings=%v active=%d deleted_row=%d facts=%d sum=%d undo=%d dates=%v status=%v amounts=%v series_deleted=%v marked=%v", stage, amount(businessField[obj](t, bal, "anchor"), "amount"), amount(bal, "computed_balance"), amount(forecast, "current_balance"), amount(forecast, "required_remaining"), amount(forecast, "day_cost_remaining"), amount(forecast, "money_for_life"), evenings, len(businessField[[]obj](t, listed, "events")), soft, facts, sum, undos, dates, states, values, deleted, marked)
			}
			attempt := func(label, who, method, suffix, status string) {
				var payload []byte
				if status != "" {
					payload, _ = json.Marshal(map[string]string{"status": status})
				}
				req := httptest.NewRequest(method, "/api/v1"+path+suffix, bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+who)
				w := httptest.NewRecorder()
				api.router.ServeHTTP(w, req)
				var response struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if w.Code >= 400 {
					if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
				}
				t.Logf("%s %s /events/{id}%s %s -> %d %s", label, method, suffix, status, w.Code, response.Error.Code)
			}
			observe("before")
			attempt("other", other, "DELETE", "", "")
			observe("after foreign request")
			attempt("owner", token, "DELETE", "", "")
			observe("after delete")
			attempt("repeat", token, "DELETE", "", "")
			observe("after retry")
			attempt("owner", token, "GET", "", "")
			attempt("owner", token, "PUT", "/occurrences/"+d1, "PLANNED")
			attempt("owner", token, "PUT", "/occurrences/"+d2, "PLANNED")
			attempt("owner", token, "PUT", "/occurrences/"+d2, "CANCELLED")
			attempt("owner", token, "PUT", "/occurrences/"+d2, "CONFIRMED")
			observe("after status attempts")
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			api, store = persistentBusinessAPI(t, file, &now)
			token = api.login("dv13-synthetic")
			observe("reopened")
			attempt("reopened", token, "DELETE", "", "")
			attempt("reopened", token, "PUT", "/occurrences/"+d1, "PLANNED")
			observe("final")
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
