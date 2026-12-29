package savings_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/google/uuid"
)

func TestGoalCommandShapeAndNameLimits(t *testing.T) {
	for _, kind := range []savings.Kind{savings.KindCreate, savings.KindRename, savings.KindArchive, savings.KindRestore} {
		cmd := savings.Command{Kind: kind, ID: uuid.New(), ExpectedVersion: "v"}
		if kind != savings.KindCreate {
			cmd.GoalID = rent
		}
		if kind == savings.KindCreate || kind == savings.KindRename {
			for _, name := range []string{"", " \n ", "а\nя", "а\x00я", "а\u0081я", strings.Repeat("Я", 81), "\xff"} {
				cmd.Name = name
				if !errors.Is(cmd.Validate(), domain.ErrValidation) {
					t.Fatalf("%s accepted %q", kind, name)
				}
			}
			for _, name := range []string{"Я", " " + strings.Repeat("Я", 80) + " ", strings.Repeat("🏠", 80)} {
				cmd.Name = name
				if err := cmd.Validate(); err != nil {
					t.Fatalf("%s rejected %q: %v", kind, name, err)
				}
			}
		} else {
			cmd.Name = "unused"
			if !errors.Is(cmd.Validate(), domain.ErrValidation) {
				t.Fatalf("%s accepted extra name", kind)
			}
			cmd.Name = ""
		}
		if err := cmd.Validate(); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		cmd.Amount = 1
		if !errors.Is(cmd.Validate(), domain.ErrValidation) {
			t.Fatalf("%s accepted amount", kind)
		}
		cmd.Amount = 0
		if kind == savings.KindCreate {
			cmd.GoalID = rent
		} else {
			cmd.GoalID = uuid.Nil
		}
		if !errors.Is(cmd.Validate(), domain.ErrValidation) {
			t.Fatalf("%s accepted incorrect goal ID", kind)
		}
	}
}

func TestGoalForecastByStableKeyAndActualDate(t *testing.T) {
	today := domain.CalendarDate{Year: 2026, Month: 7, Day: 9}
	now := today.Time()
	input := domain.FinancialSnapshot{
		Settings:    domain.UserSettings{HorizonPolicy: domain.HorizonNextIncome},
		PlanGoalIDs: make(map[domain.OperationKey]uuid.UUID),
		Transfers:   []domain.SavingsTransfer{{ToGoalID: rent, Amount: 10000, EffectiveAt: now, Sequence: 1}},
	}
	add := func(goal uuid.UUID, date domain.CalendarDate, amount int64, necessity domain.EventNecessity) domain.OperationKey {
		e := domain.FinancialEvent{ID: uuid.New(), Kind: domain.EventKindExpense, Amount: domain.Rub(amount), Necessity: necessity,
			Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: date}}
		if goal == uuid.Nil {
			e.Kind = domain.EventKindIncome
		}
		input.Events = append(input.Events, e)
		key := domain.OperationKey{EventID: e.ID, OriginalDate: date}
		if goal != uuid.Nil {
			input.PlanGoalIDs[key] = goal
		}
		return key
	}
	// The first income was cancelled, so tomorrow is the excluded payday.
	income := add(uuid.Nil, today, 100, domain.NecessityRequired)
	add(uuid.Nil, today.AddDays(1), 100, domain.NecessityRequired)
	input.Occurrences = []domain.EventOccurrence{{EventID: income.EventID, Date: today, Status: domain.OccurrenceCancelled}}
	late := add(rent, today.AddDays(-1), 3000, domain.NecessityRequired)
	add(rent, today.AddDays(-1), 500, domain.NecessityOptional)
	add(phone, today, 70, domain.NecessityRequired)
	add(rent, today.AddDays(4000), 999, domain.NecessityRequired)

	// Only this one occurrence from an unbounded rule now belongs to the goal.
	original := add(rent, today.AddDays(-2), 5000, domain.NecessityRequired)
	rule := &input.Events[len(input.Events)-1].Recurrence
	rule.Type, rule.IntervalDays = domain.RecurrenceEveryNDays, new(1)
	replacement := add(rent, today.AddDays(1), 8000, domain.NecessityRequired)
	delete(input.PlanGoalIDs, replacement)
	input.OperationExceptions = []domain.OperationException{{Key: original, ReplacementID: &replacement.EventID}}
	cancelled := add(rent, today, 130, domain.NecessityOptional)
	input.Occurrences = append(input.Occurrences, domain.EventOccurrence{EventID: cancelled.EventID, Date: today, Status: domain.OccurrenceCancelled})
	deleted := add(rent, today, 120, domain.NecessityRequired)
	input.OperationExceptions = append(input.OperationExceptions, domain.OperationException{Key: deleted})

	state, err := savings.BuildState(t.Context(), input, []savings.GoalInfo{{ID: rent}, {ID: phone}}, 101, now)
	if err != nil || state.Revision != 101 || state.HorizonDate != today || len(state.Plans) != 5 || state.Free != nil {
		t.Fatalf("projection: %+v, %v", state, err)
	}
	for _, test := range []struct {
		day         int
		exclude     *domain.OperationKey
		extra, want int64
		keys        []domain.OperationKey
	}{
		{0, nil, 0, 7000, []domain.OperationKey{late}},
		{1, nil, 0, -1000, []domain.OperationKey{late, original}},
		{1, &original, 9000, -2000, []domain.OperationKey{late}},
		{1, &original, 0, 7000, []domain.OperationKey{late}},
		{1, &replacement, 0, -1000, []domain.OperationKey{late, original}},
		{0, &original, 6000, 1000, []domain.OperationKey{late}},
	} {
		got, plans, err := state.ForecastGoal(rent, today.AddDays(test.day), test.exclude, test.extra)
		var keys []domain.OperationKey
		for _, plan := range plans {
			keys = append(keys, plan.OperationKey())
		}
		if err != nil || got != test.want || !reflect.DeepEqual(keys, test.keys) {
			t.Fatalf("%+v: forecast %d, keys %v, error %v", test, got, keys, err)
		}
	}
	if state.Goals[rent].Balance != 10000 || len(state.Plans) != 5 {
		t.Fatal("preview mutated state")
	}
}

func TestGoalForecastRangeAndAccess(t *testing.T) {
	date := domain.CalendarDate{Year: 2026, Month: 7, Day: 9}
	state := savings.State{Result: savings.Result{Snapshot: balances(0, domain.MaxMoney, 0)}}
	state.Plans = []domain.EventOccurrence{{PlannedGoalID: rent, Date: date, Amount: domain.Rub(domain.MaxMoney), Necessity: domain.NecessityRequired}}
	got, plans, err := state.ForecastGoal(rent, date, nil, domain.MaxMoney)
	if err != nil || got != -domain.MaxMoney || len(plans) != 1 {
		t.Fatalf("exact boundary lost: %d, %v", got, err)
	}
	state.Goals[rent] = savings.Goal{Balance: domain.MaxMoney - 1}
	_, plans, err = state.ForecastGoal(rent, date, nil, domain.MaxMoney)
	rejected(t, savings.Result{}, err, domain.ErrConflict, "CALCULATION_OVERFLOW")
	if plans != nil {
		t.Fatal("overflow returned partial plans")
	}
	_, _, err = state.ForecastGoal(archived, date, nil, 0)
	rejected(t, savings.Result{}, err, domain.ErrConflict, "GOAL_ARCHIVED")
	_, _, err = state.ForecastGoal(absent, date, nil, 0)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown goal: %v", err)
	}
	for _, n := range []int64{-1, domain.MaxMoney + 1} {
		if _, _, err := state.ForecastGoal(rent, date, nil, n); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("accepted extra amount %d", n)
		}
	}
}
