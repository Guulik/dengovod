package httptransport_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func TestStandaloneBoundaryTodayReserve(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(0, july11+morning, 1, july11)
	income := q.send("create", opCreate(opPlan(july11, "INCOME", 1), opFact(july11+"T09:00:00Z", false)))
	q.send("create", opCreate(opPlan(july11, "EXPENSE", domain.MaxMoney), opFact(july11+noon, false)))

	// The actual balance would still fit. Today's remaining kopeck would not.
	checkForecastRollback(q, "delete", boundaryEntry(q, income.ID).command(), 1-domain.MaxMoney)
}

func TestStandaloneBoundaryRequiredPlan(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(0, july11+morning, 0, july11)
	q.send("create", opCreate(opPlan(july11, "EXPENSE", domain.MaxMoney-1), nil))
	small := q.send("create", opCreate(opPlan(july11, "EXPENSE", 1), nil))

	cmd := boundaryEntry(q, small.ID).edit(opPlan(july11, "EXPENSE", 2))
	checkForecastRollback(q, "edit", cmd, 0)
}

func boundaryEntry(q *opQA, id string) opEntry {
	q.t.Helper()
	rows, _ := q.day(july11, 2)
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	q.t.Fatal("missing target operation")
	return opEntry{}
}

func checkForecastRollback(q *opQA, action string, cmd opBody, balance int64) {
	t := q.t
	t.Helper()
	q.totals(balance, -domain.MaxMoney)
	rows, day := q.day(july11, 2)
	businessMoney(t, day, "expected_balance", -domain.MaxMoney)
	before := q.counts()
	for range 2 {
		opCode(t, q.reject(action, cmd, 409), "CALCULATION_OVERFLOW")
		q.reopen()
		q.unchanged(before)
		q.totals(balance, -domain.MaxMoney)
		after, day := q.day(july11, 2)
		businessMoney(t, day, "expected_balance", -domain.MaxMoney)
		if !reflect.DeepEqual(after, rows) {
			t.Fatalf("%s changed calendar entries despite rollback", action)
		}
	}
}

func TestStandaloneBoundaryUnrelatedOverflow(t *testing.T) {
	for _, action := range []string{"unconfirm", "delete"} {
		t.Run(action, func(t *testing.T) {
			q := newOpQA(t, july11)
			q.setup(100, july9+morning, 0, july11)
			q.send("create", opCreate(opPlan(july9, "EXPENSE", 10), opFact(july9+noon, false)))
			q.anchor(0, july10+morning)
			q.send("create", opCreate(opPlan(july11, "EXPENSE", domain.MaxMoney), opFact(july11+morning, false)))
			q.anchor(200, july11+noon)
			// The retroactive reserve only overflows between the last two anchors.
			q.call("POST", "/day-cost-overrides", opBody{
				"date_from": july10, "date_to": july10, "daily_amount": opMoney(1),
			}, 201)
			q.reopen()
			q.totals(200, 200)
			q.evening(july9, 1, 90)
			q.evening(july10, 0, -1)
			q.one(july11, "CONFIRMED", domain.MaxMoney)
			paid := q.one(july9, "CONFIRMED", 10)
			cmd := paid.command()
			receipt := q.send(action, cmd)
			q.reopen()
			before := q.counts()
			q.repeat(action, cmd, receipt)
			q.unchanged(before)
			if action == "unconfirm" {
				plan := q.one(july9, "PLANNED", 10)
				if !receipt.Restored || plan.ID != paid.ID {
					t.Fatal("original plan not restored")
				}
				q.evening(july9, 1, 100)
			} else {
				q.evening(july9, 0, 100)
			}
			q.evening(july10, 0, -1)
			q.one(july11, "CONFIRMED", domain.MaxMoney)
			q.totals(200, 200)
		})
	}
}

// Build an empty 005 schema from the same SQL files, then seed the old plan
// before the first production Open applies 006. No operation commands exist yet.
func overflowProfile005(t *testing.T) *opQA {
	t.Helper()
	q := &opQA{t: t, file: filepath.Join(t.TempDir(), "old.db")}
	q.at(july11 + morning)
	db, err := sql.Open("sqlite", q.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, name TEXT NOT NULL,
		checksum TEXT NOT NULL, applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')))`)
	files, err := filepath.Glob("../../repository/sqlite/migrations/00[1-5]_*.sql")
	if err != nil || len(files) != 5 {
		t.Fatalf("expected migrations 001 to 005, got %v: %v", files, err)
	}
	for i, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		script := strings.ReplaceAll(string(data), "\r\n", "\n")
		exec(script)
		exec("INSERT INTO schema_migrations(version,name,checksum) VALUES(?,?,?)", i+1, filepath.Base(path), fmt.Sprintf("%x", sha256.Sum256([]byte(script))))
	}
	owner := uuid.New()
	exec("INSERT INTO users(id,login,created_at) VALUES(?, 'owner', ?)", owner, q.now)
	exec("INSERT INTO settings(user_id,horizon_policy,horizon_custom_date,updated_at) VALUES(?,'CUSTOM_DATE',?,?)", owner, july11, q.now)
	exec("INSERT INTO base_day_cost_history(user_id,effective_from,amount) VALUES(?,'0001-01-01',0)", owner)
	exec("UPDATE ledger_clock SET value=1 WHERE id=1")
	exec("INSERT INTO anchors(id,user_id,amount,anchored_at,created_at,sequence) VALUES(?,?,?,?,?,1)", uuid.New(), owner, domain.MaxMoney-100, q.now, q.now)
	exec(`INSERT INTO financial_events(id,user_id,kind,necessity,amount,recurrence_type,start_date,created_at,updated_at)
		VALUES(?,?,'INCOME','REQUIRED',200,'NONE',?,?,?)`, uuid.New(), owner, july11, q.now, q.now)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	q.at(july11 + noon)
	q.open("owner")
	return q
}

func boundaryRows(q *opQA, date string) []opEntry {
	t := q.t
	t.Helper()
	before := q.counts()
	out := q.call("GET", "/calendar?view=operations&from="+date+"&to="+date, nil, 200)
	q.unchanged(before)
	days := businessField[[]opJSON](t, out, "days")
	if string(out["summary"]) != "null" || len(days) != 1 || businessField[string](t, days[0], "date") != date {
		t.Fatal("expected one day without a calculated summary")
	}
	if _, exists := days[0]["expected_balance"]; exists {
		t.Fatal("uncalculated day includes a balance")
	}
	businessMoney(t, days[0], "day_cost", 0)
	rows := businessField[[]opEntry](t, days[0], "events")
	version := businessField[string](t, out, "version")
	for _, row := range rows {
		if row.Version == "" || row.Version != version {
			t.Fatal("operation version differs from its snapshot")
		}
	}
	return rows
}

func boundaryPlan(q *opQA, date string, amount int64) opEntry {
	q.t.Helper()
	rows := boundaryRows(q, date)
	if len(rows) != 1 || rows[0].Status != "PLANNED" || rows[0].Scheduled != date || rows[0].Amount.Amount != amount {
		q.t.Fatalf("missing versioned plan: %+v", rows)
	}
	return rows[0]
}

func TestStandaloneBoundaryRecovery005(t *testing.T) {
	q := overflowProfile005(t)
	q.reopen()
	const balance = domain.MaxMoney - 100
	q.balance(balance)
	for _, path := range []string{"/forecast", "/calendar?from=" + july11 + "&to=" + july11} {
		opCode(t, q.call("GET", path, nil, 409), "CALCULATION_OVERFLOW")
	}
	plan := boundaryPlan(q, july11, 200)
	if plan.Kind != "INCOME" {
		t.Fatal("lost old income")
	}
	cmd := plan.command()
	r := q.send("delete", cmd)
	q.reopen()
	q.repeat("delete", cmd, r)
	q.totals(balance, balance)
	q.evening(july11, 0, balance)
}

func TestStandaloneBoundaryOldCategory(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(100, july11+morning, 0, july11)
	cats, err := q.store.ListCategories(t.Context(), q.owner)
	if err != nil {
		t.Fatal(err)
	}
	e := q.oldRule(domain.EventKindIncome, 20, july11, july11)
	for _, c := range cats {
		if c.Kind == domain.EventKindExpense {
			e.CategoryID = &c.ID
			break
		}
	}
	if e.CategoryID == nil {
		t.Fatal("missing expense category")
	}
	if err := q.store.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	q.reopen()
	plan := q.one(july11, "PLANNED", 20)
	if plan.Category != e.CategoryID.String() {
		t.Fatal("missing old category before confirmation")
	}
	invalid := opPlan(july11, "INCOME", 20)
	invalid["category_id"] = e.CategoryID.String()
	before := q.counts()
	q.reject("create", opCreate(invalid, nil), 400)
	q.reject("edit", plan.edit(invalid), 400)
	q.unchanged(before)
	cmd := plan.confirm(july11 + noon)
	r := q.send("confirm", cmd)
	q.reopen()
	q.repeat("confirm", cmd, r)
	paid := q.one(july11, "CONFIRMED", 20)
	if paid.Category != e.CategoryID.String() || paid.Kind != "INCOME" || paid.ID != plan.ID {
		t.Fatal("confirmation changed the old category or payment")
	}
	q.totals(120, 120)
}

func TestStandaloneBoundaryDistantPlan(t *testing.T) {
	const far = "2050-07-11"
	q := newOpQA(t, july11)
	q.setup(100, july11+morning, 0, july11)
	q.oldRule(domain.EventKindExpense, 10, july11, july12)
	q.send("edit", q.one(july11, "PLANNED", 10).edit(opPlan(far, "EXPENSE", 20)))
	q.reopen()
	q.evening(july11, 0, 100)
	q.totals(100, 100)
	moved := boundaryPlan(q, far, 20)
	q.send("edit", moved.edit(opPlan(far, "EXPENSE", 25)))
	revised := boundaryPlan(q, far, 25)
	if moved.ID != revised.ID || revised.Original != july11 {
		t.Fatal("distant edit lost original key")
	}
	q.send("delete", revised.command())
	q.reopen()
	if len(boundaryRows(q, far)) != 0 {
		t.Fatal("deleted payment remains in distant calendar")
	}
	q.day(july11, 0)
	q.one(july12, "PLANNED", 10)
	q.totals(100, 100)
}

func TestStandaloneBoundaryOldForecastAndNewDayOverflow(t *testing.T) {
	q := overflowProfile005(t)
	q.oldRule(domain.EventKindExpense, domain.MaxMoney-1, july12, july12)
	small := q.oldRule(domain.EventKindExpense, 1, july12, july12)
	opCode(t, q.call("GET", "/forecast", nil, 409), "CALCULATION_OVERFLOW")
	before := q.counts()
	rows := boundaryRows(q, july12)
	if len(rows) != 2 {
		t.Fatal("expected both expenses")
	}
	var target opEntry
	for _, row := range rows {
		if row.EventID == small.ID.String() {
			target = row
		}
	}
	if target.ID == "" || target.Amount.Amount != 1 {
		t.Fatal("missing one-kopeck expense")
	}
	// Today's broken forecast must not hide a new overflow in tomorrow's expenses.
	cmd := target.edit(opPlan(july12, "EXPENSE", 2))
	opCode(t, q.reject("edit", cmd, 409), "CALCULATION_OVERFLOW")
	q.unchanged(before)
	q.send("delete", boundaryPlan(q, july11, 200).command())
	q.reopen()
	q.totals(domain.MaxMoney-100, domain.MaxMoney-100)
	q.evening(july12, 2, -100)
}

func TestStandaloneBoundaryDenseSchedule(t *testing.T) {
	q := newOpQA(t, july11)
	q.setup(100, july11+morning, 0, july11)
	rules := make(map[string]bool)
	for range 55 {
		e := q.oldRule(domain.EventKindExpense, 1, july11, "")
		rules[e.ID.String()] = true
	}
	far := q.now.AddDate(0, 0, 3660)
	date := far.Format(time.DateOnly)
	// The date itself is allowed, but 55 * 3661 exceeds the ordinary projection cap.
	result := q.call("GET", "/calendar?from="+date+"&to="+date, nil, 400)
	opCode(t, result, "VALIDATION_ERROR")
	details := businessField[[]opJSON](t, businessField[opJSON](t, result, "error"), "details")
	if len(details) != 1 || businessField[string](t, details[0], "field") != "range" {
		t.Fatal("expected occurrence limit on the calculated window")
	}

	rows := boundaryRows(q, date)
	if len(rows) != 55 {
		t.Fatalf("expected 55 plans before deletion, got %d entries", len(rows))
	}
	target := rows[0]
	if !rules[target.EventID] || target.Status != "PLANNED" || target.ID != target.EventID+":"+date {
		t.Fatalf("unexpected deletion target %+v", target)
	}
	cmd := target.command()
	receipt := q.send("delete", cmd)
	q.reopen()
	before := q.counts()
	q.repeat("delete", cmd, receipt)
	from, to := far.AddDate(0, 0, -1).Format(time.DateOnly), far.AddDate(0, 0, 1).Format(time.DateOnly)
	out := q.call("GET", "/calendar?view=operations&from="+from+"&to="+to, nil, 200)
	q.unchanged(before)
	days := businessField[[]opJSON](t, out, "days")
	if len(days) != 3 || string(out["summary"]) != "null" || businessField[string](t, out, "version") != receipt.Version {
		t.Fatal("expected three days without totals at the committed version")
	}
	for i, count := range []int{55, 54, 55} {
		day := days[i]
		d := []string{from, date, to}[i]
		want := maps.Clone(rules)
		if d == date {
			delete(want, target.EventID)
		}
		entries := businessField[[]opEntry](t, day, "events")
		if businessField[string](t, day, "date") != d || len(entries) != count || len(day) != 3 {
			t.Fatalf("%s: expected %d plans without calculated totals, got %d entries", d, count, len(entries))
		}
		businessMoney(t, day, "day_cost", 0)
		for _, row := range entries {
			if !want[row.EventID] || row.ID != row.EventID+":"+d || row.Scheduled != d || row.Original != d ||
				row.Status != "PLANNED" || row.Available == nil || !*row.Available || row.Effective != nil ||
				row.Kind != "EXPENSE" || row.Necessity != "REQUIRED" ||
				row.Amount.Amount != 1 || row.Amount.Currency != "RUB" || row.Version != receipt.Version {
				t.Fatalf("%s: unexpected or duplicate payment %+v", d, row)
			}
			delete(want, row.EventID)
		}
	}
}
