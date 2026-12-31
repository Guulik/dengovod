package play

import (
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func TestPlayRunwayBoundsAndCurrentStatus(t *testing.T) {
	for _, v := range []struct {
		initial, extra int
		ok             bool
	}{
		{0, 366, true}, {0, 367, false}, {360, 6, true}, {360, 7, false}, {365, 1, true},
		{366, 1, false}, {-1, 1, false}, {10, 0, false}, {10, -1, false},
	} {
		if (CheckRunwayStart(v.initial, v.extra) == nil) != v.ok {
			t.Errorf("wrong interval validation for %+v", v)
		}
	}
	c := Challenge{InitialDays: new(360), ExtraDays: new(5)}
	if c.RunwayStatus() != "unavailable" {
		t.Fatal("missing data counted as an estimate")
	}
	for _, tc := range []struct {
		days int
		want string
	}{{365, "success"}, {366, "success"}, {364, "active"}, {0, "active"}} {
		c.CurrentDays = &tc.days
		if c.RunwayStatus() != tc.want {
			t.Errorf("incorrect status at %d", tc.days)
		}
	}
}

func TestPlayDeadlineInclusive(t *testing.T) {
	last := domain.CalendarDate{Year: 2026, Month: 7, Day: 15}
	c := Challenge{Deadline: new(last.String()), Target: new(int64(1000))}
	if c.SaveStatus(last, 999, true) != "active" || c.SaveStatus(last, 1000, true) != "success" ||
		c.SaveStatus(last, 1000, false) != "unavailable" || c.SaveStatus(last.AddDays(1), 1001, true) != "expired" {
		t.Fatal("incorrect outcome on or after deadline")
	}
}
