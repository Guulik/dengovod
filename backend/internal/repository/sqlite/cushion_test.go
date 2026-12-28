package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCushionSnapshotPinsClockBeforeMidnight(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "test.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	execSQL(t, a.db, "PRAGMA journal_mode=WAL")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	u, err := a.ProvisionUser(ctx, "rollover")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 7, 9, 20, 59, 59, 0, time.UTC)
	clock := before
	snap, stamp, err := a.CushionSnapshot(ctx, u.ID, func() time.Time {
		sampled := clock
		clock = clock.Add(time.Second)
		if _, err := b.db.ExecContext(ctx, "UPDATE settings SET base_day_cost=500 WHERE user_id=?", u.ID); err != nil {
			t.Fatal(err)
		}
		return sampled
	})
	if err != nil || snap.Settings.BaseDayCost.Amount != 0 || !stamp.Equal(before) {
		t.Fatal(err, snap.Settings, stamp)
	}
	after, stamp, err := a.CushionSnapshot(ctx, u.ID, func() time.Time { return clock })
	if err != nil || after.Settings.BaseDayCost.Amount != 500 || !stamp.Equal(clock) {
		t.Fatal(err, after.Settings, stamp)
	}
}
