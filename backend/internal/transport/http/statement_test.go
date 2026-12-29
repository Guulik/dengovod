package httptransport

import (
	"encoding/json"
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

func TestStatementHistory(t *testing.T) {
	ctx := t.Context()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app := service.New(s)
	now := time.Date(2026, 7, 6, 15, 0, 0, 0, domain.Moscow)
	app.Now = func() time.Time { return now }
	owner, token, err := app.Login(ctx, "synthetic-1")
	if err != nil {
		t.Fatal(err)
	}
	other, otherToken, err := app.Login(ctx, "synthetic-2")
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(app)
	snapshot := func(id uuid.UUID) domain.FinancialSnapshot {
		t.Helper()
		v, err := s.FinancialSnapshot(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	body := func(csv string) string {
		raw, err := json.Marshal(map[string]string{"csv": csv})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const csv = "Дата;Сумма;Описание\n04.07.2026;-12,34;Из файла\n05.07.2026 00:00;15;В день сверки\n01.07.2026;+10;Доход"
	request := func(bearer, data string, want int) string {
		t.Helper()
		w := sendOperationRequest(router, "POST", "import/preview", bearer, data)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
		return w.Body.String()
	}
	request("", body(csv), 401)
	if _, err := app.SetAnchor(ctx, owner.ID, 5000, now.AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(request(otherToken, body(csv), 409), "ANCHOR_REQUIRED") {
		t.Fatal("other profile used first anchor")
	}
	for _, invalid := range []string{`{}`, `{"csv":null}`, `{"csv":"x","csv":"x"}`, `{"csv":"x","owner":"x"}`, `{"csv":23}`, `{"csv":"x"}{}`, body("private-value"), body(strings.Repeat("a", 1<<20)), body(csv) + "\xff"} {
		if strings.Contains(request(token, invalid, 400), "private-value") {
			t.Fatal("input reflected")
		}
	}
	type row struct {
		Line      int             `json:"line"`
		Command   json.RawMessage `json:"command"`
		Error     *string         `json:"error"`
		Duplicate bool            `json:"possible_duplicate"`
	}
	preview := func(bearer, data string) []row {
		t.Helper()
		var p struct {
			Anchor  string    `json:"anchor_date"`
			Dataset uuid.UUID `json:"dataset_id"`
			Rows    []row     `json:"rows"`
		}
		if err := json.Unmarshal([]byte(request(bearer, body(data), 200)), &p); err != nil {
			t.Fatal(err)
		}
		id, err := s.DatasetID(ctx)
		if err != nil || id != p.Dataset || p.Anchor != "2026-07-05" {
			t.Fatal("invalid preview scope", err)
		}
		return p.Rows
	}
	before := snapshot(owner.ID)
	edge := preview(token, "Дата;Сумма;Описание\n0099-12-31;1;До границы\n0100-01-01 00:00;1;Граница")
	if len(edge) != 2 || edge[0].Error == nil || edge[1].Error != nil {
		t.Fatal("incorrect calendar limit")
	}
	const prefix = "Дата;Сумма;Описание\n2026-07-01;1;"
	large := body(prefix + strings.Repeat("x", (1<<20)-len(body(prefix))))
	if len(large) != 1<<20 || !strings.Contains(request(token, large, 200), "слишком") {
		t.Fatal("oversized command offered for posting")
	}
	request(token, large+" ", 400)

	balance, err := app.GetBalance(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := preview(token, csv)
	if len(rows) != 3 || rows[0].Duplicate || rows[0].Error != nil || rows[1].Error == nil || string(rows[1].Command) != "null" || rows[1].Line != 3 || rows[2].Error != nil {
		t.Fatalf("unexpected preview: %+v", rows)
	}
	if !reflect.DeepEqual(before, snapshot(owner.ID)) {
		t.Fatal("preview changed financial state")
	}
	cmd, err := ParseOperation("create", rows[0].Command)
	id, _ := s.DatasetID(ctx)
	if err != nil || cmd.ExpectedDatasetID != id || !cmd.FundingAware || cmd.Fact.CountsTowardDayBudget || cmd.Plan.Amount != domain.Rub(1234) {
		t.Fatal("unusable command", err)
	}
	send := func(raw string, want int) string {
		t.Helper()
		w := sendOperationRequest(router, "POST", "operations/create", token, raw)
		if w.Code != want {
			t.Fatalf("create %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	stale := strings.Replace(string(rows[0].Command), id.String(), uuid.NewString(), 1)
	if !strings.Contains(send(stale, 409), "DATASET_CHANGED") || !reflect.DeepEqual(before, snapshot(owner.ID)) {
		t.Fatal("wrong dataset allowed")
	}
	receipt := send(string(rows[0].Command), 200)
	again := preview(token, "date,description,amount\n2026-07-01,Доход,10\n2026-07-04 12:00,Из файла,-12.34")
	if !again[1].Duplicate || again[0].Duplicate || send(string(again[1].Command), 200) != receipt {
		t.Fatal("retry not idempotent")
	}
	if !preview(token, "Date,Amount,Description\n2026-07-04 23:00,-12.34,Other")[0].Duplicate {
		t.Fatal("possible manual duplicate not flagged")
	}
	after := snapshot(owner.ID)
	if len(after.Occurrences) != 1 || after.Occurrences[0].Status != domain.OccurrenceConfirmed || after.Occurrences[0].CountsTowardDayBudget || !reflect.DeepEqual(before.DayCosts, after.DayCosts) || len(after.Transfers) != 0 {
		t.Fatal("unexpected financial effect")
	}
	if got, err := app.GetBalance(ctx, owner.ID); err != nil || !reflect.DeepEqual(got, balance) {
		t.Fatal("current balance changed", err)
	}
	if _, err := app.SetAnchor(ctx, other.ID, 300, now.AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	if preview(otherToken, csv)[0].Duplicate || len(snapshot(other.ID).Occurrences) != 0 {
		t.Fatal("leaked another profile's data")
	}
}
