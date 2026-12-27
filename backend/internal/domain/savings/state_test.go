package savings_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestBuildStateReconciliationOnlyResetsFree(t *testing.T) {
	midnight := time.Date(2026, 7, 2, 0, 0, 0, 0, domain.Moscow)
	at := midnight.Add(-time.Nanosecond)
	archivedAt := at.Add(-time.Hour)
	info := []savings.GoalInfo{{ID: rent, Name: "Аренда"}, {ID: phone, Name: "Телефон"}, {ID: archived, Name: "Архив", ArchivedAt: &archivedAt}}
	snapshot := domain.FinancialSnapshot{
		Settings: domain.UserSettings{BaseDayCost: domain.Rub(100)},
		Anchors:  []domain.BalanceAnchor{{Amount: domain.Rub(70), AnchoredAt: at, Sequence: 3}},
		Transfers: []domain.SavingsTransfer{
			{FromGoalID: rent, ToGoalID: phone, Amount: 40, EffectiveAt: midnight, Sequence: 5},
			{FromGoalID: rent, Amount: 5, EffectiveAt: at, Sequence: 4},
			{ToGoalID: rent, Amount: 30, EffectiveAt: at.UTC(), Sequence: 2},
			{ToGoalID: phone, Amount: 8, EffectiveAt: midnight.Add(time.Nanosecond), Sequence: 6},
		},
		NeedsBalanceReview: true,
	}
	original := slices.Clone(snapshot.Transfers)
	before, err := savings.BuildState(t.Context(), snapshot, info, 1, at)
	checkResult(t, before.Result, err, 75, 25, 0, 25, 100, 0)
	after, err := savings.BuildState(t.Context(), snapshot, info, 1, midnight)
	checkResult(t, after.Result, err, -25, -15, 40, 25, 0, 0)
	if !after.AsOf.Equal(midnight) || !after.NeedsBalanceReview || !reflect.DeepEqual(after.GoalsInfo, info) || !slices.Equal(original, snapshot.Transfers) {
		t.Fatal("lost metadata or changed transfer order")
	}
	info[0].Name = ""
	archivedAt = time.Time{}
	if after.GoalsInfo[0].Name != "Аренда" || after.GoalsInfo[2].ArchivedAt.IsZero() {
		t.Fatal("state retained mutable caller data")
	}
}

func TestBuildStateWithoutAnchorKeepsSignedGoals(t *testing.T) {
	now := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	snapshot := domain.FinancialSnapshot{
		Anchors:   []domain.BalanceAnchor{{AnchoredAt: now.Add(time.Nanosecond), Amount: domain.Rub(100), Sequence: 2}},
		Transfers: []domain.SavingsTransfer{{FromGoalID: rent, ToGoalID: phone, Amount: 1, EffectiveAt: now, Sequence: 1}},
	}
	state, err := savings.BuildState(t.Context(), snapshot, []savings.GoalInfo{{ID: rent}, {ID: phone}}, 1, now)
	if err != nil || state.Free != nil || state.Total != nil || state.InGoals != 0 || state.Goals[rent].Balance != -1 || state.Goals[phone].Balance != 1 {
		t.Fatalf("state = %+v, error = %v", state, err)
	}
}

func TestBuildStateVersionBoundaries(t *testing.T) {
	midnight := time.Date(2026, 7, 1, 21, 0, 0, 0, time.UTC)
	now := midnight.Add(-time.Minute)
	anchor := now.Add(time.Second)
	fact := anchor.Add(time.Nanosecond)
	legacy := fact.Add(time.Nanosecond)
	move := legacy.Add(time.Nanosecond)
	snapshot := domain.FinancialSnapshot{
		Settings: domain.UserSettings{UserID: uuid.UUID{10}},
		Anchors:  []domain.BalanceAnchor{{AnchoredAt: anchor, Amount: domain.Rub(5), Sequence: 1}},
		Occurrences: []domain.EventOccurrence{
			{Status: domain.OccurrenceConfirmed, Kind: domain.EventKindExpense, EffectiveAt: &fact, Amount: domain.Rub(2), Sequence: 2},
			{Status: domain.OccurrenceCancelled, EffectiveAt: new(now.Add(time.Millisecond))},
		},
		LegacyFacts: []domain.EventOccurrence{{Status: domain.OccurrenceConfirmed, Kind: domain.EventKindIncome, EffectiveAt: &legacy, Amount: domain.Rub(2), Sequence: 3}},
		Transfers:   []domain.SavingsTransfer{{FromGoalID: rent, ToGoalID: phone, Amount: 1, EffectiveAt: move, Sequence: 4}},
	}
	version := func(at time.Time, rev int64) string {
		t.Helper()
		state, err := savings.BuildState(t.Context(), snapshot, []savings.GoalInfo{{ID: rent}, {ID: phone}}, rev, at)
		if err != nil || state.Version == "" {
			t.Fatalf("version at %v: %q, %v", at, state.Version, err)
		}
		return state.Version
	}
	initial := version(now, 1)
	if initial != version(anchor.Add(-time.Nanosecond).In(domain.Moscow), 1) {
		t.Fatal("a read or a cancelled occurrence invalidated an unchanged draft")
	}
	seen := map[string]bool{initial: true}
	for _, at := range []time.Time{anchor, fact, legacy, move, midnight} {
		v := version(at, 1)
		if seen[v] {
			t.Fatalf("version did not change at %v", at)
		}
		seen[v] = true
	}
	if version(now, 2) == initial {
		t.Fatal("revision ignored")
	}
	snapshot.Settings.UserID = uuid.UUID{11}
	if version(now, 1) == initial {
		t.Fatal("version reused across profiles")
	}
}

func TestBuildStateRejectsInconsistentLedger(t *testing.T) {
	now := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	goals := []savings.GoalInfo{{ID: rent}}
	for _, tc := range []struct {
		name     string
		goals    []savings.GoalInfo
		from, to uuid.UUID
	}{
		{"unknown destination", goals, rent, absent},
		{"unknown source", goals, absent, rent},
		{"free to free", goals, uuid.Nil, uuid.Nil},
		{"same goal", goals, rent, rent},
		{"invalid goal ID", []savings.GoalInfo{{}}, uuid.Nil, rent},
		{"duplicate goal ID", []savings.GoalInfo{{ID: rent}, {ID: rent}}, uuid.Nil, rent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := domain.FinancialSnapshot{Transfers: []domain.SavingsTransfer{{FromGoalID: tc.from, ToGoalID: tc.to, Amount: 1, Sequence: 1, EffectiveAt: now}}}
			state, err := savings.BuildState(t.Context(), snapshot, tc.goals, 1, now)
			if err == nil || !reflect.DeepEqual(state, savings.State{}) {
				t.Fatalf("expected error without partial state, got %+v and %v", state, err)
			}
		})
	}
	// The reconciliation resets free funds to M while the goal still holds one.
	snapshot := domain.FinancialSnapshot{
		Transfers: []domain.SavingsTransfer{{ToGoalID: rent, Amount: 1, EffectiveAt: now, Sequence: 1}},
		Anchors:   []domain.BalanceAnchor{{AnchoredAt: now, Amount: domain.Rub(domain.MaxMoney), Sequence: 2}},
	}
	got, err := savings.BuildState(t.Context(), snapshot, goals, 1, now)
	rejected(t, got.Result, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := savings.BuildState(ctx, domain.FinancialSnapshot{}, nil, 0, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
