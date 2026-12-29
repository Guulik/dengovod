package httptransport_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	statementPath   = "/import/preview"
	statementToday  = "2028-03-01"
	statementAnchor = "2028-02-29T21:10:00Z" // 00:10 Moscow
	statementHeader = "Дата;Сумма;Описание\n"
)

func (q *opQA) statementRows(csv string, count int) []opJSON {
	q.t.Helper()
	before := q.counts()
	out := q.budgetReport("POST", statementPath, opBody{"csv": csv}, 200)
	identity := q.call("GET", "/sync/identity", nil, 200)
	id := businessField[uuid.UUID](q.t, identity, "dataset_id")
	playFields(q.t, out, opBody{"anchor_date": statementToday, "dataset_id": id})
	rows := businessField[[]opJSON](q.t, out, "rows")
	if len(rows) != count {
		q.t.Fatalf("got %d rows, want %d", len(rows), count)
	}
	for _, row := range rows {
		if string(row["command"]) == "null" {
			if businessField[string](q.t, row, "error") == "" {
				q.t.Fatal("rejected row without an explanation")
			}
			continue
		}
		playFields(q.t, row, opBody{"error": nil})
		cmd := businessField[opJSON](q.t, row, "command")
		playFields(q.t, cmd, opBody{"expected_dataset_id": id, "funding_aware": true})
		if businessField[uuid.UUID](q.t, cmd, "command_id") == uuid.Nil {
			q.t.Fatal("missing command id")
		}
		playFields(q.t, businessField[opJSON](q.t, cmd, "plan"), opBody{"necessity": "REQUIRED", "category_id": nil, "goal_id": nil})
		playFields(q.t, businessField[opJSON](q.t, cmd, "fact"), opBody{"goal_id": nil, "counts_toward_day_budget": false})
	}
	q.unchanged(before)
	return rows
}

func statementCommand(t *testing.T, row opJSON, line int, duplicate bool) opBody {
	t.Helper()
	playFields(t, row, opBody{"line": line, "possible_duplicate": duplicate, "error": nil})
	return businessField[opBody](t, row, "command")
}

func TestStatementIndependentHistory(t *testing.T) {
	q := newOpQA(t, statementToday)
	q.setup(500_000, statementAnchor, 1_001, statementToday)
	q.totals(500_000, 498_999)
	before := q.counts()
	rows := q.statementRows("\ufeff"+statementHeader+
		"29.02.2028 23:59:59;-12,30;\"Проезд; зона 1\"\r\n"+
		"28.02.2028;+1500,01;Доход\r\n\r\n"+
		"2028-02-29 23:59:59;-12.3;\"Проезд; зона 1\"\r\n"+
		"27.02.2028;-10;Пропустить\r\n", 4)
	expense := statementCommand(t, rows[0], 2, true)
	income := statementCommand(t, rows[1], 3, false)
	duplicate := statementCommand(t, rows[2], 5, true)
	statementCommand(t, rows[3], 6, false)
	if duplicate["command_id"] != expense["command_id"] {
		t.Fatal("the same payment has different command IDs")
	}
	q.day("2028-02-29", 0)
	payment := q.send("create", expense)
	q.repeat("create", duplicate, payment)
	playFields(t, q.monthlyAnalytics("2028-02"), opBody{"income_kopecks": 0, "expenses_kopecks": 1230, "surplus_kopecks": -1230})
	deposit := q.send("create", income)
	after := q.counts()
	if after.commands-before.commands != 2 || after.states-before.states != 2 || after.events-before.events != 2 {
		t.Fatalf("expected two receipts and two facts: %+v -> %+v", before, after)
	}

	q.reopen()
	reordered := q.statementRows("Description,AMOUNT,Operation date\n"+
		" Доход ,\"1500,01\",2028-02-28 12:00\n"+
		"Проезд; зона 1,-12.30,2028-02-29 23:59:59", 2)
	q.repeat("create", statementCommand(t, reordered[0], 2, true), deposit)
	q.repeat("create", statementCommand(t, reordered[1], 3, true), payment)
	q.unchanged(after)
	q.day("2028-02-27", 0)
	in := q.one("2028-02-28", "CONFIRMED", 150_001)
	out := q.one("2028-02-29", "CONFIRMED", 1_230)
	if in.ID != deposit.ID || in.Kind != "INCOME" || in.Effective.UTC().Format("15:04:05") != "09:00:00" ||
		out.ID != payment.ID || out.Kind != "EXPENSE" || out.Effective.UTC().Format("15:04:05") != "20:59:59" ||
		out.Comment != "Проезд; зона 1" || out.Marked || out.Category != "" {
		t.Fatal("calendar differs from selected statement facts")
	}
	playFields(t, q.monthlyAnalytics("2028-02"), opBody{"income_kopecks": 150_001, "expenses_kopecks": 1_230, "surplus_kopecks": 148_771})
	playFields(t, q.monthlyAnalytics("2028-03"), opBody{"income_kopecks": 0, "expenses_kopecks": 0})
	q.totals(500_000, 498_999)
	_, today := q.day(statementToday, 0)
	businessMoney(t, today, "day_cost", 1_001)
}

func TestStatementIndependentCutoff(t *testing.T) {
	q := newOpQA(t, statementToday)
	body := opBody{"csv": statementHeader + "29.02.2028;1;OK"}
	anon := *q
	anon.token = ""
	anon.call("POST", statementPath, body, 401)
	opCode(t, q.budgetReport("POST", statementPath, body, 409), "ANCHOR_REQUIRED")
	q.anchor(500_000, statementAnchor)
	q.at("2028-02-29T21:09:59Z")
	opCode(t, q.budgetReport("POST", statementPath, body, 409), "ANCHOR_REQUIRED")
	q.at(statementAnchor)
	rows := q.statementRows(statementHeader+
		"29.02.2028 23:59:59;+0.01;OK\n"+
		"01.03.2028 00:00:00;1;До сверки в тот же день\n"+
		"01.03.2028 00:10;1;Момент сверки\n"+
		"02.03.2028;1;Будущее", 4)
	for i, row := range rows[1:] {
		playFields(t, row, opBody{"line": i + 3, "command": nil})
	}
	q.send("create", statementCommand(t, rows[0], 2, false))
	q.one("2028-02-29", "CONFIRMED", 1)
	q.balance(500_000)
}

func TestStatementIndependentDataset(t *testing.T) {
	q := newOpQA(t, statementToday)
	q.anchor(500_000, statementAnchor)
	const data = statementHeader + "29.02.2028;-1;Поездка"
	old := statementCommand(t, q.statementRows(data, 1)[0], 2, false)
	// Model the identity rotation performed on restore, without a real backup.
	db, err := sql.Open("sqlite", q.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE dataset_identity SET dataset_id=?", uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	before := q.counts()
	opCode(t, q.reject("create", old, 409), "DATASET_CHANGED")
	q.unchanged(before)
	q.day("2028-02-29", 0)
	fresh := statementCommand(t, q.statementRows(data, 1)[0], 2, false)
	if fresh["command_id"] == old["command_id"] {
		t.Fatal("old key survived dataset rotation")
	}
	q.send("create", fresh)
	q.one("2028-02-29", "CONFIRMED", 100)
	q.balance(500_000)
}

func TestStatementIndependentInvalidInput(t *testing.T) {
	q := newOpQA(t, statementToday)
	q.anchor(500_000, statementAnchor)
	before := q.counts()
	const sample = "29.02.2028;1;QA_PRIVATE\n"
	for name, body := range map[string]opBody{
		"extra":            {"csv": statementHeader + sample, "owner_id": q.owner},
		"type":             {"csv": []string{sample}},
		"duplicate_header": {"csv": "Дата;Сумма;Описание;Amount\n" + sample},
		"bad_quote":        {"csv": statementHeader + sample + "\"QA_PRIVATE"},
		"too_many":         {"csv": statementHeader + strings.Repeat(sample, 1001)},
		"body_limit":       {"csv": statementHeader + sample + strings.Repeat("\n", 1<<19)},
	} {
		w := q.request("POST", statementPath, body)
		if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "QA_PRIVATE") {
			t.Errorf("%s: expected private 400 response, got HTTP %d", name, w.Code)
		}
	}
	rows := q.statementRows("Дата;Сумма;Описание;Валюта;Статус\n"+
		"29.02.2027;1;QA_PRIVATE;RUB;OK\n"+
		"29.02.2028;1;QA_PRIVATE;EUR;OK\n"+
		"29.02.2028;1;QA_PRIVATE;RUB;Ожидает\n"+
		"29.02.2028;90071992547409,92;QA_PRIVATE;RUB;OK\n"+
		"29.02.2028;-0.001;QA_PRIVATE;RUB;OK\n"+
		"29.02.2028;1;QA_PRIVATE\n"+
		"29.02.2028;-90071992547409,91;Предел;₽;Выполнено", 7)
	for i, row := range rows[:6] {
		playFields(t, row, opBody{"line": i + 2, "command": nil})
		if strings.Contains(string(row["error"]), "QA_PRIVATE") {
			t.Fatal("reflected input in error")
		}
	}
	q.unchanged(before)
	q.send("create", statementCommand(t, rows[6], 8, false))
	q.one("2028-02-29", "CONFIRMED", 9_007_199_254_740_991)
	q.balance(500_000)
}

func TestStatementIndependentProfiles(t *testing.T) {
	a := newOpQA(t, statementToday)
	b := &opQA{t: t, file: a.file, now: a.now}
	b.open("other")
	a.anchor(50_000, statementAnchor)
	b.anchor(20_000, statementAnchor)
	// The existing manual payment was scheduled a day earlier and has a
	// different description. Only actual execution day, sign and amount match.
	a.send("create", opCreate(opPlan("2028-02-28", "EXPENSE", 123), opFact("2028-02-28T21:01:00Z", false)))
	const data = statementHeader + "29.02.2028;-1,23;Кино\n29.02.2028;+1,23;Доход\n28.02.2028;-1,23;Кино"
	rows := a.statementRows(data, 3)
	first := statementCommand(t, rows[0], 2, true)
	statementCommand(t, rows[1], 3, false)
	statementCommand(t, rows[2], 4, false)
	other := statementCommand(t, b.statementRows(data, 3)[0], 2, false)
	if first["command_id"] == other["command_id"] {
		t.Fatal("same key for different owners")
	}
	b.day("2028-02-29", 0)
	bPaid := b.send("create", other)
	a.one("2028-02-29", "CONFIRMED", 123)
	aPaid := a.send("create", first)
	if aPaid.ID == bPaid.ID {
		t.Fatal("shared receipt")
	}
	a.day("2028-02-29", 2)
	b.one("2028-02-29", "CONFIRMED", 123)
	playFields(t, a.monthlyAnalytics("2028-02"), opBody{"expenses_kopecks": 246, "income_kopecks": 0})
	playFields(t, b.monthlyAnalytics("2028-02"), opBody{"expenses_kopecks": 123, "income_kopecks": 0})
	a.balance(50_000)
	b.balance(20_000)
}

func TestStatementIndependentConcurrentRetry(t *testing.T) {
	q := newOpQA(t, statementToday)
	q.anchor(10_000, statementAnchor)
	peer := &opQA{t: t, file: q.file, now: q.now}
	peer.open("owner")
	left := statementCommand(t, q.statementRows(statementHeader+"29.02.2028;-1;Билет", 1)[0], 2, false)
	right := statementCommand(t, peer.statementRows("Date,Amount,Description\n2028-02-29 12:00:00,-1.00,Билет", 1)[0], 2, false)
	before := q.counts()
	start := make(chan struct{})
	type result struct {
		status  int
		receipt string
	}
	replies := make(chan result, 2)
	send := func(client *opQA, cmd opBody) {
		<-start
		w := client.request("POST", "/operations/create", cmd)
		replies <- result{w.Code, w.Body.String()}
	}
	go send(q, left)
	go send(peer, right)
	close(start)
	a, b := <-replies, <-replies
	if a.status != 200 || a != b {
		t.Fatalf("expected identical receipts, got HTTP %d and %d", a.status, b.status)
	}
	after := q.counts()
	if after.commands != before.commands+1 || after.states != before.states+1 || after.events != before.events+1 || after.sequence != before.sequence+1 {
		t.Fatalf("expected a single write: %+v -> %+v", before, after)
	}
	replay := peer.request("POST", "/operations/create", right)
	if replay.Code != 200 || replay.Body.String() != a.receipt {
		t.Fatal("lost receipt after the concurrent retry")
	}
	q.unchanged(after)
	peer.one("2028-02-29", "CONFIRMED", 100)
	q.balance(10_000)
}

func TestStatementIndependentEarliestDay(t *testing.T) {
	q := newOpQA(t, statementToday)
	q.anchor(10_000, statementAnchor)
	// Entire CSV fits the request, but the third command would exceed 1 MiB.
	rows := q.statementRows(statementHeader+
		"0099-12-31 23:59:59;1;Раньше\n"+
		"0100-01-01 00:00;1;Начало\n"+
		"29.02.2028;-1;"+strings.Repeat("x", (1<<20)-230), 3)
	q.send("create", statementCommand(t, rows[1], 3, false))
	result := q.call("GET", "/calendar?view=operations&from=0100-01-01&to=0100-01-01", nil, 200)
	days := businessField[[]opJSON](t, result, "days")
	if len(days) != 1 {
		t.Fatal("missing first supported day")
	}
	events := businessField[[]opEntry](t, days[0], "events")
	if len(events) != 1 || events[0].Status != "CONFIRMED" || events[0].Amount.Amount != 100 {
		t.Fatal("missing earliest fact")
	}
	q.balance(10_000)
	for _, i := range []int{0, 2} {
		if string(rows[i]["command"]) != "null" {
			t.Errorf("line %d must have an error and no command", i+2)
		}
	}
}
