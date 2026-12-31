package progress

import (
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"testing"
)

func TestGoalProgressExactBoundaries(t *testing.T) {
	const m = int64(domain.MaxMoney)
	if s := (Target{}).Status(m); s.Reached || s.Percent != nil || s.Remaining != nil {
		t.Fatal(s)
	}
	for _, tt := range []struct{ balance, target, remaining, percent int64 }{
		{-m, m, m + m, 0}, {-1, 1, 2, 0}, {0, 1, 1, 0}, {1, 3, 2, 33}, {m - 1, m, 1, 99}, {m, m, 0, 100}, {m, 1, 0, 100},
	} {
		s := (Target{Amount: &tt.target}).Status(tt.balance)
		if *s.Remaining != tt.remaining || *s.Percent != tt.percent || s.Reached != (tt.remaining == 0) {
			t.Fatalf("%+v returned %+v", tt, s)
		}
	}
}
