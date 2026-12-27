package httptransport_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

type opBody = map[string]any
type opJSON = map[string]json.RawMessage

type opQA struct {
	t      *testing.T
	file   string
	store  *sqlite.Store
	router http.Handler
	now    time.Time
	token  string
	owner  uuid.UUID
}

func newOpQA(t *testing.T, today string) *opQA {
	t.Helper()
	q := &opQA{t: t, file: filepath.Join(t.TempDir(), "operations.db")}
	q.at(today + "T12:00:00Z")
	q.open("owner")
	return q
}

func (q *opQA) at(when string) {
	q.t.Helper()
	v, err := time.Parse(time.RFC3339Nano, when)
	if err != nil {
		q.t.Fatal(err)
	}
	q.now = v
}

func (q *opQA) open(login string) {
	q.t.Helper()
	s, err := sqlite.Open(q.file)
	if err != nil {
		q.t.Fatal(err)
	}
	q.t.Cleanup(func() { _ = s.Close() })
	q.store = s
	app := service.New(s)
	app.Now = func() time.Time { return q.now }
	// The historical HTTP test adapter must never intercept these requests.
	q.router = httptransport.NewRouter(app)
	q.token = ""
	auth := q.call("POST", "/auth/login", opBody{"login": login}, 200)
	q.token = businessField[string](q.t, auth, "token")
	q.owner = businessField[uuid.UUID](q.t, businessField[opJSON](q.t, auth, "user"), "id")
}

func (q *opQA) reopen() {
	q.t.Helper()
	if err := q.store.Close(); err != nil {
		q.t.Fatal(err)
	}
	q.open("owner")
}

// Safe to call from competing writers. Only the test goroutine asserts results.
func (q *opQA) request(method, path string, body opBody) *httptest.ResponseRecorder {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			panic(err)
		}
	}
	req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	if q.token != "" {
		req.Header.Set("Authorization", "Bearer "+q.token)
	}
	w := httptest.NewRecorder()
	q.router.ServeHTTP(w, req)
	return w
}

func (q *opQA) call(method, path string, body opBody, want int) opJSON {
	q.t.Helper()
	w := q.request(method, path, body)
	if w.Code != want {
		q.t.Fatalf("%s %s: got HTTP %d, want %d", method, path, w.Code, want)
	}
	var result opJSON
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		q.t.Fatalf("%s: %v", path, err)
	}
	return result
}

func opCode(t *testing.T, r opJSON, want string) {
	t.Helper()
	got := businessField[string](t, businessField[opJSON](t, r, "error"), "code")
	if got != want {
		t.Fatalf("got error %q, want %q", got, want)
	}
}

func opMoney(n int64) opBody { return opBody{"amount": n, "currency": "RUB"} }

func (q *opQA) setup(anchor int64, when string, cost int64, horizon string) {
	q.t.Helper()
	q.call("PUT", "/settings", opBody{"base_day_cost": opMoney(cost), "horizon_policy": "CUSTOM_DATE", "horizon_custom_date": horizon}, 200)
	q.anchor(anchor, when)
}

func (q *opQA) anchor(n int64, when string) {
	q.t.Helper()
	q.call("POST", "/balance/anchor", opBody{"amount": opMoney(n), "anchored_at": when}, 201)
}

func (q *opQA) balance(n int64) {
	q.t.Helper()
	businessMoney(q.t, q.call("GET", "/balance", nil, 200), "computed_balance", n)
}

func (q *opQA) totals(free, life int64) {
	q.t.Helper()
	q.balance(free)
	f := q.call("GET", "/forecast", nil, 200)
	businessMoney(q.t, f, "current_balance", free)
	businessMoney(q.t, f, "money_for_life", life)
}

type opEntry struct {
	ID        string `json:"operation_id"`
	EventID   string `json:"event_id"`
	Original  string `json:"occurrence_date"`
	Scheduled string `json:"scheduled_date"`
	Available *bool  `json:"plan_available"`
	Version   string
	Status    string
	Kind      string
	Necessity string
	Comment   string
	Category  string `json:"category_id"`
	Amount    struct {
		Amount   int64
		Currency string
	}
	Effective *time.Time `json:"effective_at"`
	Marked    bool       `json:"counts_toward_day_budget"`
}

func (q *opQA) day(date string, count int) ([]opEntry, opJSON) {
	q.t.Helper()
	out := q.call("GET", "/calendar?from="+date+"&to="+date, nil, 200)
	version := businessField[string](q.t, out, "version")
	if _, err := strconv.ParseUint(version, 10, 64); err != nil {
		q.t.Fatalf("bad calendar version %q", version)
	}
	days := businessField[[]opJSON](q.t, out, "days")
	if len(days) != 1 || businessField[string](q.t, days[0], "date") != date {
		q.t.Fatalf("wrong calendar window for %s", date)
	}
	items := businessField[[]opEntry](q.t, days[0], "events")
	if len(items) != count {
		q.t.Fatalf("%s: got %d operations, want %d: %+v", date, len(items), count, items)
	}
	for _, item := range items {
		if item.ID != item.EventID+":"+item.Original || item.Version != version || item.Amount.Currency != "RUB" || item.Scheduled == "" {
			q.t.Fatalf("inconsistent calendar row %+v", item)
		}
		if item.Available == nil || item.Status == "PLANNED" && !*item.Available {
			q.t.Fatalf("invalid plan_available in %s on %s", item.Status, date)
		}
		if item.Status == "CONFIRMED" {
			if item.Effective == nil || domain.DateFromTime(*item.Effective).String() != date {
				q.t.Fatalf("wrong execution day: %+v", item)
			}
		} else if item.Scheduled != date || item.Effective != nil {
			q.t.Fatalf("wrong plan day: %+v", item)
		}
	}
	return items, days[0]
}

func (q *opQA) one(date, status string, amount int64) opEntry {
	q.t.Helper()
	rows, _ := q.day(date, 1)
	if rows[0].Status != status || rows[0].Amount.Amount != amount {
		q.t.Fatalf("%s: expected %s %d, got %+v", date, status, amount, rows[0])
	}
	return rows[0]
}

func (q *opQA) evening(date string, count int, want int64) {
	q.t.Helper()
	_, day := q.day(date, count)
	businessMoney(q.t, day, "expected_balance", want)
}

func opPlan(date, kind string, n int64) opBody {
	return opBody{"date": date, "kind": kind, "necessity": "REQUIRED", "amount": opMoney(n), "comment": "QA", "category_id": nil}
}

func opFact(at string, marked bool) opBody {
	return opBody{"effective_at": at, "counts_toward_day_budget": marked}
}

func opCreate(plan opBody, fact opBody) opBody {
	b := opBody{"command_id": uuid.NewString(), "plan": plan}
	if fact != nil {
		b["fact"] = fact
	}
	return b
}

func (e opEntry) command() opBody {
	return opBody{"command_id": uuid.NewString(), "operation_id": e.ID, "expected_version": e.Version}
}

func (e opEntry) edit(plan opBody) opBody {
	b := e.command()
	b["plan"] = plan
	return b
}

func (e opEntry) confirm(at string) opBody {
	b := e.command()
	b["fact"] = opFact(at, false)
	return b
}

type opReceipt struct {
	ID, Version string
	Restored    bool
}

func (q *opQA) send(action string, cmd opBody) opReceipt {
	q.t.Helper()
	out := q.call("POST", "/operations/"+action, cmd, 200)
	r := opReceipt{businessField[string](q.t, out, "operation_id"), businessField[string](q.t, out, "version"), businessField[bool](q.t, out, "plan_restored")}
	if _, err := strconv.ParseUint(r.Version, 10, 64); err != nil || r.Version == cmd["expected_version"] || r.ID == "" || action != "create" && r.ID != cmd["operation_id"] {
		q.t.Fatalf("bad %s receipt %+v", action, r)
	}
	if action != "unconfirm" && r.Restored != (action == "restore") {
		q.t.Fatalf("bad %s restoration flag", action)
	}
	return r
}

func (q *opQA) repeat(action string, cmd opBody, want opReceipt) {
	q.t.Helper()
	if got := q.send(action, cmd); got != want {
		q.t.Fatalf("replayed %s: %+v, want %+v", action, got, want)
	}
}

func (q *opQA) reject(action string, cmd opBody, status int) opJSON {
	q.t.Helper()
	return q.call("POST", "/operations/"+action, cmd, status)
}

// Old rules and facts enter only through the pre-transition store methods.
func (q *opQA) oldRule(kind domain.EventKind, n int64, start, end string) domain.FinancialEvent {
	q.t.Helper()
	date, err := domain.ParseDate(start)
	if err != nil {
		q.t.Fatal(err)
	}
	rule := domain.RecurrenceRule{Type: domain.RecurrenceEveryNDays, StartDate: date, IntervalDays: new(1)}
	if end != "" {
		last, err := domain.ParseDate(end)
		if err != nil {
			q.t.Fatal(err)
		}
		rule.Until = &last
	}
	e := domain.FinancialEvent{ID: uuid.New(), UserID: q.owner, Kind: kind, Amount: domain.Rub(n), Necessity: domain.NecessityRequired, Comment: "old", Recurrence: rule, CreatedAt: q.now, UpdatedAt: q.now}
	if err := q.store.CreateEvent(q.t.Context(), e); err != nil {
		q.t.Fatal(err)
	}
	return e
}

func (q *opQA) oldStatus(e domain.FinancialEvent, date string, status domain.OccurrenceStatus) {
	q.t.Helper()
	day, err := domain.ParseDate(date)
	if err != nil {
		q.t.Fatal(err)
	}
	_, err = q.store.ChangeOccurrence(q.t.Context(), q.owner, e.ID, day, domain.OccurrenceChange{Status: status, Now: q.now})
	if err != nil {
		q.t.Fatal(err)
	}
}

type opCounts struct{ revision, sequence, events, states, undos, exceptions, commands int64 }

func (q *opQA) counts() opCounts {
	q.t.Helper()
	db, err := sql.Open("sqlite", "file:"+q.file+"?mode=ro")
	if err != nil {
		q.t.Fatal(err)
	}
	defer db.Close()
	var c opCounts
	err = db.QueryRowContext(q.t.Context(), `SELECT revision,
 (SELECT value FROM ledger_clock WHERE id=1),
 (SELECT count(*) FROM financial_events),
 (SELECT count(*) FROM occurrence_states),
 (SELECT count(*) FROM occurrence_unconfirmations),
 (SELECT count(*) FROM operation_exceptions),
 (SELECT count(*) FROM operation_commands)
 FROM financial_versions WHERE user_id=?`, q.owner).Scan(&c.revision, &c.sequence, &c.events, &c.states, &c.undos, &c.exceptions, &c.commands)
	if err != nil {
		q.t.Fatal(err)
	}
	return c
}

func (q *opQA) unchanged(before opCounts) {
	q.t.Helper()
	if after := q.counts(); after != before {
		q.t.Fatalf("unexpected changes: %+v -> %+v", before, after)
	}
}
