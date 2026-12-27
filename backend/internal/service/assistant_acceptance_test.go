package service_test

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
)

func TestAssistantAcceptanceMidnightOverspendAndUI(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := t.Context()
	yesterday := snapshotDate(t, "2026-12-18")
	today := yesterday.AddDays(1)
	end := today.AddDays(1)
	settings, err := q.app.GetSettings(ctx, q.owner)
	snapshotOK(t, err)
	settings.HorizonPolicy = domain.HorizonCustomDate
	settings.HorizonCustomDate = &end
	settings.BaseDayCost = domain.Rub(500)
	_, err = q.app.UpdateSettings(ctx, settings)
	snapshotOK(t, err)
	q.anchor(10000, q.now)
	cost := q.event(yesterday.String(), domain.EventKindExpense, 700, nil, "marked")
	marked := true
	q.now = today.Time().Add(-time.Nanosecond)
	q.change(cost, domain.OccurrenceConfirmed, nil, &marked)
	q.now = today.Time()
	income := q.event(today.String(), domain.EventKindIncome, 100, nil, "at midnight")
	q.change(income, domain.OccurrenceConfirmed, nil, nil)
	q.event(end.String(), domain.EventKindExpense, 300, nil, "outside requested days")
	_, err = q.app.CreateEvent(ctx, domain.FinancialEvent{
		UserID: q.owner, Kind: domain.EventKindExpense, Necessity: domain.NecessityOptional,
		Amount: domain.Rub(200), Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: today},
	})
	snapshotOK(t, err)

	calls := 0
	q.app.Now = func() time.Time { calls++; return q.now }
	s := q.read(yesterday.String(), today.String())
	if calls != 1 || s.AsOf.Location() != time.UTC || !s.AsOf.Equal(q.now) {
		t.Fatalf("clock calls=%d as_of=%v", calls, s.AsOf)
	}
	if len(s.Operations) != 2 || s.Operations[0].EventID != cost.ID || s.Operations[1].EventID != income.ID ||
		len(s.Cashflow) != 2 || len(s.Plans) != 1 {
		t.Fatal("wrong Moscow day or range membership")
	}
	// Overspending exhausts yesterday's reserve. Today the optional plan
	// affects the evening balance only. Tomorrow still affects the summary.
	q.balance(s, 9400, 9400)
	f := s.Forecast
	if f == nil || f.HorizonDate != end.String() || f.HorizonPolicy != domain.HorizonCustomDate ||
		f.DaysUntilHorizon != 2 || f.CurrentBalance.Amount != 9400 || f.MoneyForLife.Amount != 8100 ||
		f.RequiredRemaining.Amount != 300 || f.OptionalRemaining.Amount != 200 ||
		f.DayCostRemaining.Amount != 1000 {
		t.Fatalf("wrong summary: %+v", f)
	}
	ui, err := q.app.Calendar(ctx, q.owner, yesterday, today)
	snapshotOK(t, err)
	if len(ui.Days) != 2 {
		t.Fatal("UI calendar did not return both days")
	}
	for i, want := range []int64{9300, 8700} {
		d, u := s.Cashflow[i], ui.Days[i]
		if d.Date != u.Date.String() || d.ExpectedBalance == nil || d.ExpectedBalance.Amount != want ||
			u.ExpectedBalance == nil || u.ExpectedBalance.Amount != want ||
			d.MoneyForLife == nil || u.MoneyForLife == nil || d.MoneyForLife.Amount != u.MoneyForLife.Amount ||
			d.IncomeTotal.Amount != u.IncomeTotal.Amount || d.RequiredTotal.Amount != u.RequiredTotal.Amount ||
			d.OptionalTotal.Amount != u.OptionalTotal.Amount || d.DayCost.Amount != u.DayCost.Amount {
			t.Fatalf("day %d diverges from UI or manual balance", i)
		}
	}
	if s.Cashflow[0].RequiredTotal.Amount != 700 ||
		s.Cashflow[1].IncomeTotal.Amount != 100 ||
		s.Cashflow[1].OptionalTotal.Amount != 200 || s.Cashflow[1].MoneyForLife.Amount != 7900 {
		t.Fatal("cashflow includes a duplicate fact or reserve")
	}
}

func TestAssistantAcceptanceSalaryBoundary(t *testing.T) {
	q := newSnapshotQA(t)
	ctx := t.Context()
	cats, err := q.app.ListCategories(ctx, q.owner)
	snapshotOK(t, err)
	for _, cat := range cats {
		if cat.SystemCode == nil || *cat.SystemCode != domain.CategorySystemSalary {
			continue
		}
		settings, err := q.app.GetSettings(ctx, q.owner)
		snapshotOK(t, err)
		settings.HorizonPolicy = domain.HorizonNextIncome
		_, err = q.app.UpdateSettings(ctx, settings)
		snapshotOK(t, err)
		q.anchor(1000, q.now)
		today := q.event("2026-12-18", domain.EventKindIncome, 100, &cat.ID, "today")
		tomorrow := q.event("2026-12-19", domain.EventKindIncome, 200, &cat.ID, "tomorrow")
		s := q.read("2026-12-18", "2026-12-19")
		// NEXT_INCOME explicitly includes today. next_salary specifies a future date.
		if s.Forecast == nil || s.Forecast.HorizonDate != "2026-12-18" || s.Forecast.DaysUntilHorizon != 0 {
			t.Fatal("unexpected NEXT_INCOME horizon")
		}
		t.Run("FirstFutureDate", func(t *testing.T) {
			if s.NextSalary == nil || s.NextSalary.Date != "2026-12-19" || s.NextSalary.Amount.Amount != 200 {
				t.Fatal("expected first future SALARY on 2026-12-19")
			}
		})
		q.change(today, domain.OccurrenceConfirmed, nil, nil)
		q.change(tomorrow, domain.OccurrenceCancelled, nil, nil)
		s = q.read("2026-12-18", "2026-12-19")
		if s.NextSalary != nil || len(s.Operations) != 1 || len(s.Plans) != 1 ||
			s.Plans[0].Status != domain.OccurrenceCancelled ||
			s.Cashflow[1].IncomeTotal.Amount != 0 || s.Forecast == nil || s.Forecast.MoneyForLife.Amount != 1100 {
			t.Fatal("closed salaries entered forecast")
		}
		q.change(tomorrow, domain.OccurrencePlanned, nil, nil)
		s = q.read("2026-12-18", "2026-12-19")
		if s.NextSalary == nil || s.NextSalary.OccurrenceID != tomorrow.ID.String()+":2026-12-19" ||
			s.Cashflow[1].IncomeTotal.Amount != 200 ||
			s.Forecast == nil || s.Forecast.HorizonDate != "2026-12-19" {
			t.Fatal("restored salary missing")
		}
		return
	}
	t.Fatal("salary category missing")
}

func TestAssistantAcceptanceLegacyAndEventIDsAreIndependent(t *testing.T) {
	q := newSnapshotQA(t)
	// Legacy transaction IDs and event IDs are primary keys of different tables.
	event := q.event("2026-12-18", domain.EventKindExpense, 250, nil, "event")
	db, err := sql.Open("sqlite", q.path)
	snapshotOK(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), "UPDATE ledger_clock SET value=1 WHERE id=1")
	snapshotOK(t, err)
	_, err = db.ExecContext(t.Context(), "INSERT INTO legacy_facts(id,user_id,effective_at,sequence,kind,amount,comment) VALUES(?,?,?,1,'INCOME',500,'legacy')", event.ID, q.owner, "2026-12-17T09:00:00Z")
	snapshotOK(t, err)
	q.change(event, domain.OccurrenceConfirmed, nil, nil)
	s := q.read("2026-12-17", "2026-12-18")
	if len(s.Operations) != 2 {
		t.Fatalf("got %d operations", len(s.Operations))
	}
	if s.Operations[0].OccurrenceID != "legacy:"+event.ID.String() || s.Operations[1].OccurrenceID != event.ID.String()+":2026-12-18" {
		t.Fatal("legacy and event facts must use their own occurrence ID formats")
	}
}

func TestAssistantAcceptanceBoundsAndNoPartialResponse(t *testing.T) {
	q := newSnapshotQA(t)
	today := domain.DateFromTime(q.now)
	read := func(from, to domain.CalendarDate, want string) {
		t.Helper()
		s, err := q.app.AssistantSnapshot(t.Context(), q.owner, from, to)
		var de *domain.DomainError
		if !errors.As(err, &de) || de.Code != want || !reflect.DeepEqual(s, service.AssistantSnapshot{}) {
			t.Fatalf("want empty snapshot and %s, got version %d, err %v", want, s.Version, err)
		}
	}
	limit := today.AddDays(3660)
	q.read(limit.String(), limit.String())
	read(limit.AddDays(1), limit.AddDays(1), "VALIDATION_ERROR")
	every := 1
	_, err := q.app.CreateEvent(t.Context(), domain.FinancialEvent{
		UserID: q.owner, Kind: domain.EventKindIncome, Amount: domain.Rub(1), Comment: strings.Repeat("<", 2400),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceEveryNDays, IntervalDays: &every, StartDate: today.AddDays(31)},
	})
	snapshotOK(t, err)
	// JSON escapes each '<' to six bytes. A shorter request must still work.
	read(today.AddDays(31), today.AddDays(396), "VALIDATION_ERROR")
	if s := q.read(today.AddDays(31).String(), today.AddDays(31).String()); len(s.Plans) != 1 || len(s.Plans[0].Comment) != 2400 {
		t.Fatal("short range was truncated")
	}
	q.anchor(0, q.now)
	q.event(today.String(), domain.EventKindExpense, domain.MaxMoney, nil, "lower limit")
	q.event(today.AddDays(1).String(), domain.EventKindExpense, 1, nil, "below lower limit")
	read(today, today.AddDays(1), "CALCULATION_OVERFLOW")
}

func TestAssistantAcceptanceConcurrentConfirmationAndRemoval(t *testing.T) {
	q := newSnapshotQA(t)
	date := domain.DateFromTime(q.now)
	settings, err := q.app.GetSettings(t.Context(), q.owner)
	snapshotOK(t, err)
	settings.HorizonPolicy = domain.HorizonCustomDate
	settings.HorizonCustomDate = &date
	_, err = q.app.UpdateSettings(t.Context(), settings)
	snapshotOK(t, err)
	q.anchor(1000, q.now)
	expense := q.event(date.String(), domain.EventKindExpense, 101, nil, "parallel")
	store, err := sqlite.Open(q.path)
	snapshotOK(t, err)
	defer store.Close()
	writer := service.New(store)
	writer.Now = func() time.Time { return q.now }
	// Race two independent connections, including the same-time anchor boundary.
	// Both committed states give the same evening balance, but different ledgers.
	for i := 0; i < 24; i++ {
		status := domain.OccurrenceConfirmed
		if i%2 != 0 {
			status = domain.OccurrencePlanned
		}
		written := make(chan error, 1)
		go func() {
			_, err := writer.ChangeOccurrence(t.Context(), q.owner, expense.ID, date, domain.OccurrenceChange{Status: status})
			written <- err
		}()
		s, readErr := q.app.AssistantSnapshot(t.Context(), q.owner, date, date)
		snapshotOK(t, <-written)
		snapshotOK(t, readErr)
		if len(s.Operations)+len(s.Plans) != 1 ||
			len(s.Cashflow) != 1 || s.Forecast == nil || !s.AsOf.Equal(q.now) {
			t.Fatal("incomplete or duplicated occurrence")
		}
		pending := int64(len(s.Plans)) * 101
		q.balance(s, 899+pending, 899+pending)
		d := s.Cashflow[0]
		if s.Forecast.CurrentBalance.Amount != 899+pending || s.Forecast.RequiredRemaining.Amount != pending ||
			s.Forecast.MoneyForLife.Amount != 899 || d.RequiredTotal.Amount != 101 ||
			d.ExpectedBalance == nil || d.ExpectedBalance.Amount != 899 ||
			d.MoneyForLife == nil || d.MoneyForLife.Amount != 899 {
			t.Fatalf("mixed state at write %d", i)
		}
	}
	q.balance(q.read(date.String(), date.String()), 1000, 1000)
}
