// Package rules compares two test-only designs for runway challenge admission.
package rules

import (
	"errors"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/play"
	"github.com/google/uuid"
)

type decision string

const (
	allowed     decision = "allowed"
	invalid     decision = "invalid extra_days"
	unavailable decision = "RUNWAY_UNAVAILABLE"
)

type checks struct {
	command func(extra int) bool
	start   func(initial, extra int) decision
}

// Evaluate both entry points independently, even when the command would stop early.
type result struct {
	commandOK bool
	start     decision
}

func (c checks) evaluate(initial, extra int) result {
	return result{c.command(extra), c.start(initial, extra)}
}

type rule struct {
	version      int
	minExtraDays *int
}

func (p rule) variants() (inline, shared checks, err error) {
	switch p.version {
	case 1:
		if p.minExtraDays != nil {
			return checks{}, checks{}, errors.New("v1 has no parameters")
		}
		r := v1{}
		return checks{r.inlineCommand, r.inlineStart}, checks{r.sharedCommand, r.sharedStart}, nil
	case 2:
		if p.minExtraDays == nil || *p.minExtraDays < 1 || *p.minExtraDays > 366 {
			return checks{}, checks{}, errors.New("v2 requires a minimum in [1,366]")
		}
		r := v2{*p.minExtraDays}
		return checks{r.inlineCommand, r.inlineStart}, checks{r.sharedCommand, r.sharedStart}, nil
	default:
		return checks{}, checks{}, errors.New("unknown rule version")
	}
}

func TestRuleParameters(t *testing.T) {
	for i, p := range []rule{
		{}, {3, new(3)}, {1, new(0)}, {1, new(1)},
		{2, nil}, {2, new(-1)}, {2, new(0)}, {2, new(367)},
	} {
		if _, _, err := p.variants(); err == nil {
			t.Fatalf("accepted invalid rule case %d", i)
		}
	}
	for _, minimum := range []int{1, 2, 3, 366} {
		a, b, err := (rule{2, new(minimum)}).variants()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []checks{a, b} {
			if c.evaluate(0, minimum) != (result{true, allowed}) ||
				c.evaluate(0, minimum-1) != (result{false, invalid}) {
				t.Fatalf("wrong boundary for minimum %d", minimum)
			}
		}
	}
}

// Compare v1 with the two production entry points, including error codes and field.
func production(t *testing.T, initial, extra int) result {
	cmd := play.Command{
		ID: uuid.UUID{1}, GoalID: uuid.UUID{2}, Action: "runway",
		ExpectedVersion: "settings", FinancialVersion: "finance", ExtraDays: extra,
	}
	classify := func(err error) decision {
		if err == nil {
			return allowed
		}
		var e *domain.DomainError
		if errors.As(err, &e) {
			switch {
			case e.Code == "VALIDATION_ERROR" && e.Field == "extra_days":
				return invalid
			case e.Code == "RUNWAY_UNAVAILABLE":
				return unavailable
			}
		}
		t.Fatalf("unexpected domain error for (%d,%d): %v", initial, extra, err)
		return ""
	}
	command := classify(cmd.Validate())
	if command == unavailable {
		t.Fatal("command validation depends on a runway estimate")
	}
	return result{command == allowed, classify(play.CheckRunwayStart(initial, extra))}
}

func TestRunwayRuleModularity(t *testing.T) {
	a1, b1, err := (rule{version: 1}).variants()
	if err != nil {
		t.Fatal(err)
	}
	a2, b2, err := (rule{version: 2, minExtraDays: new(3)}).variants()
	if err != nil {
		t.Fatal(err)
	}

	// Negative control: only the command adopted the new minimum.
	partial := checks{a2.command, a1.start}
	var pairs, oldStarts, newStarts, commandChanges, startChanges, missed, finalChanges int
	for initial := -1; initial <= 366; initial++ {
		for extra := -1; extra <= 367; extra++ {
			pairs++
			old := production(t, initial, extra)
			// Independent oracle: exclude exactly the two formerly valid increments.
			want := old
			if extra == 1 || extra == 2 {
				want.commandOK = false
				if old.start == allowed {
					want.start = invalid
				}
			}
			if a, b := a1.evaluate(initial, extra), b1.evaluate(initial, extra); a != old || b != old {
				t.Fatalf("v1 (%d,%d): A=%v B=%v production=%v", initial, extra, a, b, old)
			}
			a, b := a2.evaluate(initial, extra), b2.evaluate(initial, extra)
			if a != want || b != want {
				t.Fatalf("v2 (%d,%d): A=%v B=%v want=%v", initial, extra, a, b, want)
			}
			if old.start == allowed {
				oldStarts++
			}
			if a.start == allowed {
				newStarts++
			}
			if old.commandOK != a.commandOK {
				commandChanges++
			}
			if old.start != a.start {
				startChanges++
			}
			mixed := partial.evaluate(initial, extra)
			if mixed.start != a.start {
				missed++
			}
			if (mixed.commandOK && mixed.start == allowed) != (a.commandOK && a.start == allowed) {
				finalChanges++
			}
		}
	}
	t.Logf("pairs=%d allowed v1=%d v2=%d changed command=%d start=%d", pairs, oldStarts, newStarts, commandChanges, startChanges)
	t.Logf("partial vs v2: start differences=%d final admission differences=%d", missed, finalChanges)
	if missed == 0 || missed != startChanges || finalChanges != 0 {
		t.Fatal("partial update should be detectable only by checking the start independently")
	}
}

func TestReplayRunwayRule(t *testing.T) {
	// A saved v1 challenge requires one extra day even after a v2 evaluation.
	saved := play.Challenge{Kind: "runway", InitialDays: new(10), ExtraDays: new(1), CurrentDays: new(11)}
	for _, tc := range []struct {
		p    rule
		want result
	}{
		{rule{1, nil}, result{true, allowed}},
		{rule{2, new(3)}, result{false, invalid}},
		{rule{1, nil}, result{true, allowed}},
	} {
		a, b, err := tc.p.variants()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []checks{a, b} {
			if got := c.evaluate(*saved.InitialDays, *saved.ExtraDays); got != tc.want {
				t.Fatalf("replay v%d: got %v want %v", tc.p.version, got, tc.want)
			}
		}
		if got := saved.RunwayStatus(); got != "success" {
			t.Fatalf("saved challenge after v%d: %s", tc.p.version, got)
		}
	}
}
