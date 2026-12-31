package savings_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestCommandValidate(t *testing.T) {
	at := time.Date(2026, 7, 1, 12, 0, 0, 0, domain.Moscow)
	for _, cmd := range []savings.Command{
		{Kind: savings.KindCreate, Name: " Копилка 🏠 "},
		{Kind: savings.KindReconcile},
		{Kind: savings.KindReconcile, Amount: domain.MaxMoney, AnchoredAt: &at},
		{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent, Amount: 1}, {GoalID: phone, Amount: 2}}},
		{Kind: savings.KindReturn, GoalID: phone, Amount: 1},
		{Kind: savings.KindMove, FromGoalID: rent, ToGoalID: phone, Amount: domain.MaxMoney},
	} {
		cmd.ID, cmd.ExpectedVersion = uuid.UUID{5}, "v1"
		if err := cmd.Validate(); err != nil {
			t.Fatalf("%s: %v", cmd.Kind, err)
		}
	}
	for _, tc := range []struct {
		name string
		cmd  savings.Command
	}{
		{"unknown kind", savings.Command{Kind: "SPEND"}},
		{"blank name", savings.Command{Kind: savings.KindCreate, Name: " \t\n"}},
		{"invalid UTF-8 name", savings.Command{Kind: savings.KindCreate, Name: "\xff"}},
		{"create with amount", savings.Command{Kind: savings.KindCreate, Name: "Цель", Amount: 1}},
		{"missing lines", savings.Command{Kind: savings.KindAllocate}},
		{"line without goal", savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{Amount: 1}}}},
		{"zero line", savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent}}}},
		{"duplicate line", savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent, Amount: 1}, {GoalID: rent, Amount: 2}}}},
		{"dated allocation", savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent, Amount: 1}}, AnchoredAt: &at}},
		{"missing goal", savings.Command{Kind: savings.KindReturn, Amount: 1}},
		{"extra lines", savings.Command{Kind: savings.KindReturn, GoalID: rent, Amount: 1, Lines: []savings.Line{}}},
		{"zero return", savings.Command{Kind: savings.KindReturn, GoalID: rent}},
		{"missing source", savings.Command{Kind: savings.KindMove, ToGoalID: phone, Amount: 1}},
		{"missing destination", savings.Command{Kind: savings.KindMove, FromGoalID: rent, Amount: 1}},
		{"same goal", savings.Command{Kind: savings.KindMove, FromGoalID: rent, ToGoalID: rent, Amount: 1}},
		{"oversized movement", savings.Command{Kind: savings.KindMove, FromGoalID: rent, ToGoalID: phone, Amount: domain.MaxMoney + 1}},
		{"reconcile goal", savings.Command{Kind: savings.KindReconcile, GoalID: rent}},
		{"extra name", savings.Command{Kind: savings.KindReconcile, Name: "Цель"}},
		{"extra source", savings.Command{Kind: savings.KindReconcile, FromGoalID: rent}},
		{"extra destination", savings.Command{Kind: savings.KindReconcile, ToGoalID: rent}},
		{"negative balance", savings.Command{Kind: savings.KindReconcile, Amount: -1}},
		{"oversized balance", savings.Command{Kind: savings.KindReconcile, Amount: domain.MaxMoney + 1}},
		{"invalid UTC year", savings.Command{Kind: savings.KindReconcile, AnchoredAt: new(time.Date(1, 1, 1, 0, 0, 0, 0, domain.Moscow))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.cmd
			cmd.ID, cmd.ExpectedVersion = uuid.UUID{5}, "v1"
			if err := cmd.Validate(); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
	for _, cmd := range []savings.Command{
		{Kind: savings.KindReconcile, ExpectedVersion: "v1"},
		{Kind: savings.KindReconcile, ID: uuid.UUID{5}},
		{Kind: savings.KindReconcile, ID: uuid.UUID{5}, ExpectedVersion: " \t"},
		{Kind: savings.KindReconcile, ID: uuid.UUID{5}, ExpectedVersion: "\xff"},
	} {
		if err := cmd.Validate(); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid metadata accepted: %+v", cmd)
		}
	}
}

func TestCommandApplyTransfers(t *testing.T) {
	before := savings.State{Result: savings.Result{Snapshot: balances(10, 4, 0), InGoals: 4, Total: new(int64(14))}}
	allocated, err := (savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent, Amount: 3}, {GoalID: phone, Amount: 7}}}).Apply(before)
	checkResult(t, allocated, err, 0, 7, 7, 14, 14, 0)
	returned, err := (savings.Command{Kind: savings.KindReturn, GoalID: rent, Amount: 4}).Apply(before)
	checkResult(t, returned, err, 14, 0, 0, 0, 14, 0)
	moved, err := (savings.Command{Kind: savings.KindMove, FromGoalID: phone, ToGoalID: rent, Amount: 2}).Apply(before)
	checkResult(t, moved, err, 10, 6, -2, 4, 14, 0)
	missing, err := (savings.Command{Kind: savings.KindAllocate, Lines: []savings.Line{{GoalID: rent, Amount: 1}, {GoalID: absent, Amount: 1}}}).Apply(before)
	rejected(t, missing, err, domain.ErrNotFound, "")
	inactive, err := (savings.Command{Kind: savings.KindMove, FromGoalID: rent, ToGoalID: archived, Amount: 1}).Apply(before)
	rejected(t, inactive, err, domain.ErrConflict, "GOAL_ARCHIVED")
	other, err := (savings.Command{Kind: savings.KindCreate, Name: "Цель"}).Apply(before)
	rejected(t, other, err, domain.ErrValidation, "")
	if !reflect.DeepEqual(before.Snapshot, balances(10, 4, 0)) {
		t.Fatal("applying commands mutated input")
	}
}
