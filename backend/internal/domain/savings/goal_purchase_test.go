package savings_test

import (
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func paidFromGoal(goal uuid.UUID, amount int64, when time.Time, seq int64) domain.EventOccurrence {
	return domain.EventOccurrence{EventID: uuid.New(), Date: domain.DateFromTime(when), Kind: domain.EventKindExpense,
		Amount: domain.Rub(amount), Status: domain.OccurrenceConfirmed, EffectiveAt: &when, Sequence: seq, FundingGoalID: goal}
}

func TestBuildStatePurchaseAcrossReconciliation(t *testing.T) {
	const rub = 100
	today := time.Date(2026, 7, 11, 0, 0, 0, 0, domain.Moscow)
	yesterday := today.Add(-time.Hour)
	info := []savings.GoalInfo{{ID: rent}, {ID: phone}, {ID: archived, ArchivedAt: &today}}
	snapshot := domain.FinancialSnapshot{
		Settings: domain.UserSettings{BaseDayCost: domain.Rub(1500 * rub)},
		Anchors: []domain.BalanceAnchor{
			{Amount: domain.Rub(101500 * rub), AnchoredAt: yesterday, Sequence: 1},
			{Amount: domain.Rub(70000 * rub), AnchoredAt: today, Sequence: 4},
		},
		Transfers: []domain.SavingsTransfer{{ToGoalID: rent, Amount: 30000 * rub, EffectiveAt: yesterday, Sequence: 2}},
	}
	for _, seq := range []int64{3, 5} {
		snapshot.Occurrences = []domain.EventOccurrence{paidFromGoal(rent, 10000*rub, yesterday, seq)}
		state, err := savings.BuildState(t.Context(), snapshot, info, 1, yesterday)
		checkResult(t, state.Result, err, 71500*rub, 20000*rub, 0, 20000*rub, 91500*rub, 0)
		state, err = savings.BuildState(t.Context(), snapshot, info, 2, today)
		checkResult(t, state.Result, err, 70000*rub, 20000*rub, 0, 20000*rub, 90000*rub, 0)
	}
	snapshot.Occurrences = nil
	for range 2 {
		state, err := savings.BuildState(t.Context(), snapshot, info, 3, today)
		checkResult(t, state.Result, err, 70000*rub, 30000*rub, 0, 30000*rub, 100000*rub, 0)
	}
}

func TestBuildStateLatePurchaseAfterReturn(t *testing.T) {
	const rub = 100
	now := time.Date(2026, 7, 11, 9, 0, 0, 0, time.UTC)
	yesterday := now.AddDate(0, 0, -1)
	info := []savings.GoalInfo{{ID: rent}, {ID: phone}, {ID: archived, ArchivedAt: &now}}
	snapshot := domain.FinancialSnapshot{
		Anchors: []domain.BalanceAnchor{{Amount: domain.Rub(1000 * rub), AnchoredAt: yesterday, Sequence: 1}},
		Transfers: []domain.SavingsTransfer{
			{FromGoalID: rent, Amount: 800 * rub, EffectiveAt: now, Sequence: 3},
			{ToGoalID: rent, Amount: 1000 * rub, EffectiveAt: yesterday, Sequence: 2},
		},
		Occurrences: []domain.EventOccurrence{paidFromGoal(rent, 500*rub, yesterday, 4)},
	}
	before, err := savings.BuildState(t.Context(), snapshot, info, 1, yesterday)
	checkResult(t, before.Result, err, 0, 500*rub, 0, 500*rub, 500*rub, 0)
	after, err := savings.BuildState(t.Context(), snapshot, info, 1, now)
	checkResult(t, after.Result, err, 800*rub, -300*rub, 0, -300*rub, 500*rub, 0)
	snapshot.Occurrences = nil
	restored, err := savings.BuildState(t.Context(), snapshot, info, 2, now)
	checkResult(t, restored.Result, err, 800*rub, 200*rub, 0, 200*rub, 1000*rub, 0)
}

func TestBuildStateGoalExpenseBeforeFirstAnchor(t *testing.T) {
	when := time.Date(2026, 7, 11, 9, 0, 0, 0, time.UTC)
	later := when.Add(time.Hour)
	info := []savings.GoalInfo{{ID: phone}}
	fact := paidFromGoal(phone, 500, when, 1)
	snapshot := domain.FinancialSnapshot{
		Occurrences: []domain.EventOccurrence{fact},
		Anchors:     []domain.BalanceAnchor{{Amount: domain.Rub(200), AnchoredAt: later, Sequence: 2}},
	}
	for _, tc := range []struct {
		asOf time.Time
		want int64
	}{{when.Add(-time.Nanosecond), 0}, {when, -500}} {
		state, err := savings.BuildState(t.Context(), snapshot, info, 1, tc.asOf)
		if err != nil || state.Free != nil || state.Total != nil || state.Goals[phone].Balance != tc.want || state.InGoals != tc.want {
			t.Fatalf("before anchor: %+v %v", state, err)
		}
	}
	if _, err := savings.BuildState(t.Context(), snapshot, nil, 1, when); err == nil {
		t.Fatal("unlisted goal accepted")
	}
	state, err := savings.BuildState(t.Context(), snapshot, info, 1, later)
	if err != nil || *state.Free != 200 || state.InGoals != -500 || *state.Total != -300 {
		t.Fatalf("first anchor: %+v %v", state, err)
	}
	snapshot.Transfers = []domain.SavingsTransfer{{ToGoalID: phone, Amount: 200, EffectiveAt: later, Sequence: 3}}
	state, err = savings.BuildState(t.Context(), snapshot, info, 2, later)
	if err != nil || *state.Free != 0 || state.InGoals != -300 || *state.Total != -300 {
		t.Fatalf("later funding: %+v %v", state, err)
	}
}
