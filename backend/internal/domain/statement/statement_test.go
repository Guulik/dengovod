package statement

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

const header = "Дата;Сумма;Описание\n"

func TestCSVCommands(t *testing.T) {
	owner, dataset := uuid.New(), uuid.New()
	now := time.Date(2026, 7, 6, 12, 0, 0, 0, domain.Moscow)
	snap := domain.FinancialSnapshot{Anchors: []domain.BalanceAnchor{
		{AnchoredAt: now.Add(time.Hour)}, {AnchoredAt: time.Date(2026, 7, 4, 21, 0, 0, 0, time.UTC)}, {AnchoredAt: now.AddDate(0, 0, -5)},
	}}
	input := "\ufeffОписание;Сумма операции;Дата операции;Валюта;Статус\r\n" +
		"\"Тест; 1\";-12,30;04.07.2026 23:59:59;rub;Успешно\r\n" +
		"Пример;+0.01;2026-07-04;₽;OK\n" +
		"Тест;1;05.07.2026 00:00;RUB;Успешно\n" +
		"\"Тест; 1\";-12.3;2026-07-04 23:59:59;RUR;SUCCESS"
	p, err := Preview(t.Context(), input, owner, dataset, snap, now)
	if err != nil || len(p.Rows) != 4 || p.AnchorDate.String() != "2026-07-05" {
		t.Fatal(p, err)
	}
	a, b, c, d := p.Rows[0], p.Rows[1], p.Rows[2], p.Rows[3]
	if a.Line != 2 || d.Line != 5 || c.Command != nil || c.Error == "" || !a.PossibleDuplicate || !d.PossibleDuplicate || a.Command.CommandID != d.Command.CommandID || b.PossibleDuplicate {
		t.Fatal(p.Rows)
	}
	cmd := a.Command
	if cmd.ExpectedDatasetID != dataset || cmd.CommandID == uuid.Nil || cmd.Action != "create" || !cmd.FundingAware || cmd.Plan.Kind != domain.EventKindExpense || cmd.Plan.Amount != domain.Rub(1230) || cmd.Plan.Comment != "Тест; 1" || cmd.Plan.GoalID != uuid.Nil || cmd.Fact.GoalID != uuid.Nil || cmd.Fact.CountsTowardDayBudget || cmd.Fact.EffectiveAt.Format(time.RFC3339) != "2026-07-04T23:59:59+03:00" {
		t.Fatal(cmd)
	}
	if b.Command.Plan.Kind != domain.EventKindIncome || b.Command.Plan.Amount != domain.Rub(1) || b.Command.Fact.EffectiveAt.Hour() != 12 {
		t.Fatal(b)
	}
	other := "date,amount,description\n2026-07-04,\"0,01\", Пример "
	for _, ids := range [][2]uuid.UUID{{owner, dataset}, {uuid.New(), dataset}, {owner, uuid.New()}} {
		p, err := Preview(t.Context(), other, ids[0], ids[1], snap, now)
		if err != nil || (p.Rows[0].Command.CommandID == b.Command.CommandID) != (ids[0] == owner && ids[1] == dataset) {
			t.Fatal("unstable or unbound command", err)
		}
	}
}

func TestBadRowsRemainVisible(t *testing.T) {
	now := time.Now()
	snap := domain.FinancialSnapshot{Anchors: []domain.BalanceAnchor{{AnchoredAt: now}}}
	var rows []string
	for _, value := range []string{"-0", "", "1e2", "12,000", "-0.001", "1 000", "--1", "1.", "1,2.3", "90071992547409.92", strings.Repeat("9", 100)} {
		rows = append(rows, "2020-02-01;"+value+";Example;RUB;OK")
	}
	rows = append(rows, "31.02.2020;1;Example;RUB;OK", "01.02.2020 24:00;1;Example;RUB;OK", "01.02.2020;1;;RUB;OK", "01.02.2020;1;Example;USD;OK", "01.02.2020;1;Example;RUB;Отказ", "01.02.2020;1;Example;RUB;", "missing", "01.02.2020;1;Example;RUB;OK;extra", "01.02.2020;1;Example;RUB;OK")
	p, err := Preview(t.Context(), "date;amount;description;currency;status\n"+strings.Join(rows, "\n"), uuid.New(), uuid.New(), snap, now)
	if err != nil || len(p.Rows) != len(rows) {
		t.Fatal(err, len(p.Rows))
	}
	for i, r := range p.Rows {
		bad := i != len(rows)-1
		if r.Line != i+2 || (r.Error != "") != bad || (r.Command == nil) != bad || strings.Contains(r.Error, "Example") {
			t.Fatalf("row %d: %+v", i, r)
		}
	}
}

func TestStatementLimits(t *testing.T) {
	now := time.Now()
	snap := domain.FinancialSnapshot{Anchors: []domain.BalanceAnchor{{AnchoredAt: now}}}
	row := "01.02.2020;90071992547409.91;Пример\n"
	for _, input := range []string{"", header, "Дата;Описание\n" + row, "Дата;Сумма;Описание;Date\n" + row, "Дата;Описание;Лишнее;Сумма\n" + row, header + row + "\"bad", header + strings.Repeat(row, 1001)} {
		if p, err := Preview(t.Context(), input, uuid.New(), uuid.New(), snap, now); !errors.Is(err, domain.ErrValidation) || len(p.Rows) > 0 {
			t.Fatal("expected complete rejection", len(input), err)
		}
	}
	p, err := Preview(t.Context(), header+strings.Repeat(row, 1000), uuid.New(), uuid.New(), snap, now)
	if err != nil || len(p.Rows) != 1000 || p.Rows[0].Command.Plan.Amount.Amount != domain.MaxMoney {
		t.Fatal(err)
	}
	snap.Anchors[0].AnchoredAt = now.Add(time.Minute)
	if _, err = Preview(t.Context(), header+row, uuid.New(), uuid.New(), snap, now); !errors.Is(err, domain.ErrAnchorRequired) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = Preview(ctx, header+row, uuid.New(), uuid.New(), snap, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
