package achievements_test

import (
	"slices"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/achievements"
	"github.com/google/uuid"
)

func TestBadgesExactKopecks(t *testing.T) {
	const maxMoney = domain.MaxMoney
	for _, tt := range []struct {
		before, after, target int64
		want                  []string
	}{
		{0, 1, 5, nil},
		{1, 2, 5, []string{"quarter"}},
		{2, 3, 5, []string{"half"}},
		{3, 5, 5, []string{"complete", "first"}},
		{25, 50, 100, []string{"half"}},
		{50, 51, 100, nil},
		{-100, 1, 1, []string{"quarter", "half", "complete", "first"}},
		{0, maxMoney / 4, maxMoney, nil},
		{maxMoney / 4, maxMoney/4 + 1, maxMoney, []string{"quarter"}},
		{maxMoney / 2, maxMoney/2 + 1, maxMoney, []string{"half"}},
		{maxMoney - 1, maxMoney, maxMoney, []string{"complete", "first"}},
	} {
		var c achievements.Collection
		err := c.Add(achievements.Deposit{GoalID: uuid.New(), Before: tt.before, After: tt.after, Target: tt.target, At: time.Unix(1, 0)})
		var got []string
		for _, badge := range c.Badges() {
			got = append(got, badge.Kind)
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Fatalf("%+v: got %v, %v", tt, got, err)
		}
	}
}

func TestBadgesRetainFirstCrossingInDepositOrder(t *testing.T) {
	var c achievements.Collection
	at := time.Date(2026, 7, 10, 21, 0, 0, 0, time.UTC)
	goals := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	for index, id := range goals {
		// Deposits from a server with a corrected clock remain in commit order.
		when := at.Add(-time.Duration(index) * time.Hour)
		for _, target := range []int64{100, 50} {
			if err := c.Add(achievements.Deposit{GoalID: id, Before: 0, After: target, Target: target, At: when}); err != nil {
				t.Fatal(err)
			}
		}
	}
	badges := c.Badges()
	if len(badges) != 20 || badges[3].Kind != "first" || badges[3].GoalID != goals[0] || badges[3].EarnedAt.Day() != 11 ||
		badges[16].Kind != "five" || badges[16].GoalID != goals[4] || badges[16].EarnedAt.Day() != 10 {
		t.Fatalf("wrong distinct goal count or ordering: %v", badges)
	}
}

func TestBadgesRejectInvalidHistory(t *testing.T) {
	var c achievements.Collection
	id := uuid.New()
	for _, d := range []achievements.Deposit{
		{After: 1, Target: 1},
		{GoalID: id, Before: -domain.MaxMoney - 1, After: 1, Target: 1},
		{GoalID: id, Before: 1, After: 1, Target: 1},
		{GoalID: id, Before: 2, After: 1, Target: 1},
		{GoalID: id, After: domain.MaxMoney + 1, Target: 1},
		{GoalID: id, After: 1},
		{GoalID: id, After: 1, Target: domain.MaxMoney + 1},
	} {
		if err := c.Add(d); err == nil || len(c.Badges()) != 0 {
			t.Fatalf("accepted %+v", d)
		}
	}
}
