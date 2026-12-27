package httptransport_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

// One isolated profile. These effects of a failed write are not visible in
// the calendar, including the marker used to recognize a repeated undo.
type occurrenceJournal struct {
	revision, sequence, facts, undos int64
}

func readOccurrenceJournal(t *testing.T, file string) occurrenceJournal {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var j occurrenceJournal
	err = db.QueryRowContext(t.Context(), `SELECT revision,
 (SELECT value FROM ledger_clock WHERE id=1),
 (SELECT count(*) FROM occurrence_states WHERE status='CONFIRMED'),
 (SELECT count(*) FROM occurrence_unconfirmations)
 FROM financial_versions`).Scan(&j.revision, &j.sequence, &j.facts, &j.undos)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func checkOccurrenceOverflow(t *testing.T, result map[string]json.RawMessage) {
	t.Helper()
	problem := businessField[map[string]json.RawMessage](t, result, "error")
	if code := businessField[string](t, problem, "code"); code != "CALCULATION_OVERFLOW" {
		t.Fatalf("expected CALCULATION_OVERFLOW, got %s", code)
	}
}

func checkDayOccurrence(t *testing.T, day map[string]json.RawMessage, id, status string, amount int64) {
	t.Helper()
	events := businessField[[]map[string]json.RawMessage](t, day, "events")
	if len(events) != 1 || businessField[string](t, events[0], "event_id") != id || businessField[string](t, events[0], "status") != status {
		t.Fatalf("expected one %s occurrence on %s, got %s", status, day["date"], day["events"])
	}
	businessMoney(t, events[0], "amount", amount)
}

func TestBusinessOccurrenceBalanceUndoIncome(t *testing.T) {
	const yesterday, today = "2026-07-10", "2026-07-11"
	for _, tc := range []struct {
		name         string
		expense      int64
		wantHTTP     int
		incomeStatus string
	}{
		{"overflow", domain.MaxMoney, http.StatusConflict, "CONFIRMED"},
		{"one kopeck less", domain.MaxMoney - 1, http.StatusOK, "PLANNED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "undo.db")
			now := time.Date(2026, 7, 10, 9, 0, 0, 0, time.UTC)
			api, store := persistentBusinessAPI(t, file, &now)
			token := api.login(t.Name())
			api.settings(token, 1, "CUSTOM_DATE", today)
			api.anchor(token, 0, yesterday+"T08:00:00Z")
			income := api.create(token, "INCOME", yesterday, 1)
			api.occurrence(token, income, yesterday, map[string]any{"status": "CONFIRMED"}, http.StatusOK)
			api.balance(token, 1)
			api.at(today + "T09:00:00Z")
			api.settings(token, 0, "CUSTOM_DATE", today)
			api.balance(token, 0)
			expense := api.create(token, "EXPENSE", today, tc.expense)
			api.occurrence(token, expense, today, map[string]any{"status": "CONFIRMED"}, http.StatusOK)
			api.balance(token, -tc.expense)

			// Yesterday's unspent kopeck remains deductible even if the income is undone.
			want := readOccurrenceJournal(t, file)
			if want.facts != 2 || want.undos != 0 {
				t.Fatalf("unexpected initial journal: %+v", want)
			}
			check := func() {
				t.Helper()
				if got := readOccurrenceJournal(t, file); got != want {
					t.Fatalf("journal %+v, want %+v", got, want)
				}
				forecast := dv8ReadState(api, token, -domain.MaxMoney)
				businessMoney(t, forecast, "money_for_life", -domain.MaxMoney)
				days := api.days(token, yesterday, today)
				businessMoney(t, days[0], "day_cost", 1)
				businessMoney(t, days[1], "day_cost", 0)
				businessMoney(t, days[1], "expected_balance", -domain.MaxMoney)
				checkDayOccurrence(t, days[0], income, tc.incomeStatus, 1)
				checkDayOccurrence(t, days[1], expense, "CONFIRMED", tc.expense)
			}
			for attempt := 0; attempt < 2; attempt++ {
				result := api.occurrence(token, income, yesterday, map[string]any{"status": "PLANNED"}, tc.wantHTTP)
				if tc.wantHTTP == http.StatusConflict {
					checkOccurrenceOverflow(t, result)
				} else if attempt == 0 {
					after := readOccurrenceJournal(t, file)
					if after.facts != 1 || after.undos != 1 || after.revision <= want.revision || after.sequence != want.sequence {
						t.Fatalf("expected a single undo, got %+v -> %+v", want, after)
					}
					want = after
				}
				check()
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			api, _ = persistentBusinessAPI(t, file, &now)
			check()
		})
	}
}

func TestBusinessOccurrenceBalanceConfirmExpense(t *testing.T) {
	const today = "2026-07-11"
	file := filepath.Join(t.TempDir(), "confirm.db")
	now := time.Date(2026, 7, 10, 9, 0, 0, 0, time.UTC)
	api, _ := persistentBusinessAPI(t, file, &now)
	token := api.login(t.Name())
	api.settings(token, 1, "CUSTOM_DATE", today)
	api.anchor(token, 0, "2026-07-10T08:00:00Z")
	api.at(today + "T09:00:00Z")
	api.settings(token, 0, "CUSTOM_DATE", today)
	id := api.create(token, "EXPENSE", today, domain.MaxMoney)
	confirm := map[string]any{"status": "CONFIRMED"}
	before := readOccurrenceJournal(t, file)
	for range 2 {
		checkOccurrenceOverflow(t, api.occurrence(token, id, today, confirm, http.StatusConflict))
		if got := readOccurrenceJournal(t, file); got != before {
			t.Fatalf("rejected confirmation changed journal: %+v -> %+v", before, got)
		}
		api.balance(token, -1)
	}

	// The plan itself exceeds the forecast until a new reconciliation absorbs
	// yesterday's cost. It must still be visible and confirmable at the boundary.
	api.anchor(token, 0, today+"T08:00:00Z")
	api.balance(token, 0)
	checkDayOccurrence(t, api.days(token, today, today)[0], id, "PLANNED", domain.MaxMoney)
	api.occurrence(token, id, today, confirm, http.StatusOK)
	api.balance(token, -domain.MaxMoney)
	checkDayOccurrence(t, api.days(token, today, today)[0], id, "CONFIRMED", domain.MaxMoney)
}

func TestBusinessOccurrenceBalanceWithoutAnchor(t *testing.T) {
	const today = "2026-07-11"
	api := newBusinessAPI(t)
	token := api.login(t.Name())
	id := api.create(token, "EXPENSE", today, 1)
	for _, status := range []string{"CONFIRMED", "PLANNED"} {
		api.occurrence(token, id, today, map[string]any{"status": status}, http.StatusOK)
		result := api.call(http.MethodGet, "/balance", token, nil, http.StatusConflict)
		problem := businessField[map[string]json.RawMessage](t, result, "error")
		if code := businessField[string](t, problem, "code"); code != "ANCHOR_REQUIRED" {
			t.Fatalf("balance after %s: got %s, want ANCHOR_REQUIRED", status, code)
		}
		checkDayOccurrence(t, api.days(token, today, today)[0], id, status, 1)
	}
}
