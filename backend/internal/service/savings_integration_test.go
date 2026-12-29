package service_test

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

type savingsProfile struct {
	db    *sqlite.Store
	app   *service.App
	owner uuid.UUID
	now   time.Time
}

func newSavingsProfile(t *testing.T) *savingsProfile {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	p := &savingsProfile{db: db, app: service.New(db), now: time.Date(2026, 12, 15, 20, 59, 59, 999999999, time.UTC)}
	p.app.Now = func() time.Time { return p.now }
	u, _, err := p.app.Login(t.Context(), "ledger-qa")
	if err != nil {
		t.Fatal(err)
	}
	p.owner = u.ID
	return p
}

func (p *savingsProfile) state(t *testing.T) savings.State {
	t.Helper()
	s, err := p.db.SavingsState(t.Context(), p.owner, p.app.Now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (p *savingsProfile) apply(t *testing.T, c savings.Command) uuid.UUID {
	t.Helper()
	c.ID, c.ExpectedVersion = uuid.New(), p.state(t).Version
	r, err := p.db.ApplySavings(t.Context(), p.owner, c, p.app.Now)
	if err != nil {
		t.Fatalf("%s: %v", c.Kind, err)
	}
	if !reflect.DeepEqual(p.state(t).ReceiptState(), r.State) {
		t.Fatalf("%s receipt disagrees with committed state", c.Kind)
	}
	return r.CreatedGoalID
}

// This fixture has no events or future reserves. Each UI projection should
// show free funds, without a synthetic income or expense for a transfer.
func (p *savingsProfile) checkFree(t *testing.T, free, goals, total int64) {
	t.Helper()
	ctx := t.Context()
	s := p.state(t)
	if s.Free == nil || *s.Free != free || s.InGoals != goals || s.Total == nil || *s.Total != total {
		t.Fatal("incorrect free funds, savings or capital")
	}
	b, err := p.app.GetBalance(ctx, p.owner)
	if err != nil || b.ComputedBalance != domain.Rub(free) {
		t.Fatalf("GetBalance disagrees with free funds: %v", err)
	}
	f, err := p.app.Forecast(ctx, p.owner)
	if err != nil || f.CurrentBalance != domain.Rub(free) || f.MoneyForLife != domain.Rub(free) {
		t.Fatalf("Forecast disagrees with free funds: %v", err)
	}
	today := domain.DateFromTime(p.now)
	c, err := p.app.Calendar(ctx, p.owner, today, today)
	if err != nil || c.Summary == nil || *c.Summary != f || len(c.Days) != 1 {
		t.Fatalf("Calendar and Forecast disagree: %v", err)
	}
	d := c.Days[0]
	if d.ExpectedBalance == nil || *d.ExpectedBalance != domain.Rub(free) || d.MoneyForLife == nil || *d.MoneyForLife != domain.Rub(free) ||
		len(d.Events) != 0 || d.IncomeTotal.Amount != 0 || d.RequiredTotal.Amount != 0 || d.OptionalTotal.Amount != 0 {
		t.Fatal("calendar included reserved funds or classified a transfer as cash flow")
	}
}

func TestSavingsIntegrationFreeFundsAndReconciliation(t *testing.T) {
	ctx := t.Context()
	p := newSavingsProfile(t)
	a := p.apply(t, savings.Command{Kind: savings.KindCreate, Name: "first"})
	b := p.apply(t, savings.Command{Kind: savings.KindCreate, Name: "second"})
	if s := p.state(t); s.Free != nil || s.Total != nil || s.InGoals != 0 {
		t.Fatal("empty goals established a balance")
	}
	// Even an empty goal requires an explicit reconciliation of free funds.
	if _, err := p.app.SetAnchor(ctx, p.owner, 1_000_000, p.now); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("legacy anchor accepted for a profile with goals: %v", err)
	}
	p.apply(t, savings.Command{Kind: savings.KindReconcile, Amount: 1_000_000})
	p.checkFree(t, 1_000_000, 0, 1_000_000)
	p.apply(t, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: a, Amount: 400_000}}})
	p.checkFree(t, 600_000, 400_000, 1_000_000)
	p.apply(t, savings.Command{Kind: savings.KindReturn, GoalID: a, Amount: 100_000})
	p.checkFree(t, 700_000, 300_000, 1_000_000)
	p.apply(t, savings.Command{Kind: savings.KindMove, FromGoalID: a, ToGoalID: b, Amount: 200_000})
	p.checkFree(t, 700_000, 300_000, 1_000_000)

	before := p.state(t)
	for _, at := range []time.Time{{}, p.now.Add(-time.Hour)} {
		_, err := p.app.SetAnchor(ctx, p.owner, 1, at)
		var problem *domain.DomainError
		if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &problem) || problem.Code != "SCOPE_REQUIRED" {
			t.Fatalf("legacy reconciliation should require scope: %v", err)
		}
		if !reflect.DeepEqual(before, p.state(t)) {
			t.Fatal("rejected reconciliation changed state or version")
		}
	}
	// All timestamps coincide. Only postings after this anchor affect F.
	p.apply(t, savings.Command{Kind: savings.KindReconcile, Amount: 765_432})
	p.checkFree(t, 765_432, 300_000, 1_065_432)
	p.apply(t, savings.Command{Kind: savings.KindReturn, GoalID: b, Amount: 1})
	p.checkFree(t, 765_433, 299_999, 1_065_432)
	if s := p.state(t); s.Goals[a].Balance != 100_000 || s.Goals[b].Balance != 199_999 {
		t.Fatal("reconciliation changed goals or replayed movements")
	}
}

func TestSavingsIntegrationMoscowMidnight(t *testing.T) {
	ctx := t.Context()
	p := newSavingsProfile(t)
	day := domain.DateFromTime(p.now)
	if _, err := p.app.CreateOverride(ctx, domain.DayCostOverride{UserID: p.owner, DateFrom: day, DateTo: day, DailyAmount: domain.Rub(15_000)}); err != nil {
		t.Fatal(err)
	}
	p.apply(t, savings.Command{Kind: savings.KindReconcile, Amount: 60_000})
	g := p.apply(t, savings.Command{Kind: savings.KindCreate, Name: "reserve"})
	p.apply(t, savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: g, Amount: 50_000}}})
	if s := p.state(t); s.Free == nil || *s.Free != 10_000 {
		t.Fatal("today's reserve already debited")
	}
	p.now = p.now.Add(time.Nanosecond)
	p.checkFree(t, -5_000, 50_000, 45_000)
	p.checkFree(t, -5_000, 50_000, 45_000)
	p.apply(t, savings.Command{Kind: savings.KindReconcile, Amount: 70_000})
	p.checkFree(t, 70_000, 50_000, 120_000)
	history, err := p.app.Calendar(ctx, p.owner, day, day.AddDays(1))
	if err != nil || len(history.Days) != 2 {
		t.Fatalf("historical calendar unavailable: %v", err)
	}
	for i, want := range []int64{-5_000, 70_000} {
		d := history.Days[i]
		if d.ExpectedBalance == nil || *d.ExpectedBalance != domain.Rub(want) || len(d.Events) != 0 {
			t.Fatalf("wrong end-of-day free balance or phantom transaction on day %d", i)
		}
	}
}
