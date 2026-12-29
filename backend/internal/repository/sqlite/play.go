package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/forecast"
	"github.com/alshatilov/dengovod/backend/internal/domain/play"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

func playSettings(ctx context.Context, tx *sql.Tx, owner uuid.UUID) (play.Settings, error) {
	var settings play.Settings
	err := tx.QueryRowContext(ctx, "SELECT version,enabled,boss_goal_id FROM play_settings WHERE user_id=?", owner).
		Scan(&settings.Version, &settings.Enabled, &settings.BossGoalID)
	if errors.Is(err, sql.ErrNoRows) {
		return play.Settings{Version: "0"}, nil
	}
	return settings, err
}

func playFinances(ctx context.Context, tx *sql.Tx, owner uuid.UUID, now time.Time) (savings.State, error) {
	rev, err := savingsRevision(ctx, tx, owner)
	if err != nil {
		return savings.State{}, err
	}
	return savingsStateTx(ctx, tx, owner, uuid.Nil, rev, now)
}

// All projections, including the calendar, use the same read transaction and clock.
func (s *Store) PlayState(ctx context.Context, owner uuid.UUID, flags rules.Flags, clock func() time.Time) (play.State, error) {
	var state play.State
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return state, err
	}
	defer tx.Rollback()
	state.Settings, err = playSettings(ctx, tx, owner)
	if err != nil {
		return state, err
	}
	now := clock().UTC()
	state.Today = domain.DateFromTime(now)
	finance, err := playFinances(ctx, tx, owner, now)
	if err != nil {
		if ctx.Err() != nil {
			return state, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, domain.ErrNotFound) {
			return state, err
		}
		// Only reads can fall back to settings. New starts still require
		// a valid financial snapshot under the write lock.
		state.FinanceUnavailable = true
	} else {
		state.FinancialVersion = finance.Version
	}
	showMetrics := state.Enabled && !state.FinanceUnavailable
	if showMetrics && flags.Achievements {
		state.Badges, err = earnedBadges(ctx, tx, owner)
		if err != nil {
			state.Badges = nil
			state.BadgeError = true
		}
	}
	err = readRows(ctx, tx, `SELECT kind,goal_id,deadline,target,initial_days,extra_days
 FROM play_challenges WHERE user_id=? AND stopped_at IS NULL ORDER BY kind`, owner, func(rows *sql.Rows) error {
		var c play.Challenge
		if err := rows.Scan(&c.Kind, &c.GoalID, &c.Deadline, &c.Target, &c.InitialDays, &c.ExtraDays); err != nil {
			return err
		}
		if !showMetrics || !flags.Challenges {
			c = play.Challenge{Kind: c.Kind, GoalID: c.GoalID}
		}
		state.Challenges = append(state.Challenges, c)
		return nil
	})
	if err != nil {
		return state, err
	}
	if showMetrics && flags.Challenges {
		for i := range state.Challenges {
			c := &state.Challenges[i]
			goal, found := finance.Goals[c.GoalID]
			active := found && !goal.Archived
			if c.Kind == "save" {
				c.Status = c.SaveStatus(state.Today, goal.Balance, active)
				continue
			}
			if active && goal.Balance >= 0 {
				days, err := playRunway(ctx, tx, owner, c.GoalID, now)
				if err == nil {
					c.CurrentDays = &days
				} else if ctx.Err() != nil {
					return state, ctx.Err()
				}
			}
			c.Status = c.RunwayStatus()
		}
	}
	return state, tx.Commit()
}

func playRunway(ctx context.Context, tx *sql.Tx, owner, goal uuid.UUID, now time.Time) (int, error) {
	snapshot, err := financialSnapshotTx(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	return forecast.GoalRunway(ctx, snapshot, now, goal)
}

func (s *Store) ApplyPlay(ctx context.Context, owner uuid.UUID, cmd play.Command, flags rules.Flags, clock func() time.Time) (string, error) {
	if err := cmd.Validate(); err != nil {
		return "", err
	}
	request, err := json.Marshal(cmd)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Acquire SQLite's write lock without touching the financial clock.
	if _, err = tx.ExecContext(ctx, "INSERT INTO play_settings(user_id) VALUES(?) ON CONFLICT(user_id) DO NOTHING", owner); err != nil {
		return "", err
	}
	var version, saved string
	err = tx.QueryRowContext(ctx, "SELECT version,request FROM play_commands WHERE user_id=? AND command_id=?", owner, cmd.ID).Scan(&version, &saved)
	if err == nil {
		if saved != string(request) {
			return "", savings.Conflict("COMMAND_ID_REUSED", "play command has different parameters")
		}
		return version, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	settings, err := playSettings(ctx, tx, owner)
	if err != nil {
		return "", err
	}
	if settings.Version != cmd.ExpectedVersion {
		return "", savings.Conflict("STALE_VERSION", "play settings have changed")
	}
	now := clock().UTC()
	switch cmd.Action {
	case "enable":
		if !flags.Achievements && !flags.Boss && !flags.Challenges {
			return "", savings.Conflict("PLAY_UNAVAILABLE", "no play options available")
		}
		settings.Enabled = true
	case "disable":
		settings.Enabled = false
	case "stop_boss":
		settings.BossGoalID = nil
	case "stop_save", "stop_runway":
		// The matched settings version pins the exact active start, even after a restart.
		err = affected(tx.ExecContext(ctx, `UPDATE play_challenges SET stopped_at=?
 WHERE user_id=? AND kind=? AND stopped_at IS NULL`, now, owner, strings.TrimPrefix(cmd.Action, "stop_")))
		if err != nil {
			return "", err
		}
	case "boss", "save", "runway":
		if !settings.Enabled || (cmd.Action == "boss" && !flags.Boss) || (cmd.Action != "boss" && !flags.Challenges) {
			return "", savings.Conflict("PLAY_UNAVAILABLE", "enable the requested option first")
		}
		if err := startPlay(ctx, tx, owner, cmd, now, &settings); err != nil {
			return "", err
		}
	}
	version = uuid.NewString()
	if err = affected(tx.ExecContext(ctx, "UPDATE play_settings SET version=?,enabled=?,boss_goal_id=? WHERE user_id=?", version, settings.Enabled, settings.BossGoalID, owner)); err != nil {
		return "", err
	}
	if err = affected(tx.ExecContext(ctx, "INSERT INTO play_commands(user_id,command_id,request,version) VALUES(?,?,?,?)", owner, cmd.ID, string(request), version)); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return version, nil
}

func startPlay(ctx context.Context, tx *sql.Tx, owner uuid.UUID, cmd play.Command, now time.Time, settings *play.Settings) error {
	finance, err := playFinances(ctx, tx, owner, now)
	if err != nil {
		return err
	}
	if finance.Version != cmd.FinancialVersion {
		return savings.Conflict("STALE_VERSION", "financial state has changed")
	}
	goal, ok := finance.Goals[cmd.GoalID]
	if !ok {
		return domain.ErrNotFound
	}
	if goal.Archived {
		return savings.Conflict("GOAL_ARCHIVED", "select an active goal")
	}
	if cmd.Action != "boss" {
		var exists bool
		err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM play_challenges WHERE user_id=? AND kind=? AND stopped_at IS NULL)", owner, cmd.Action).Scan(&exists)
		if err != nil {
			return err
		}
		if exists {
			return savings.Conflict("CHALLENGE_ACTIVE", "stop the current challenge first")
		}
	}
	if cmd.Action == "runway" {
		if goal.Balance < 0 {
			return savings.Conflict("RUNWAY_UNAVAILABLE", "goal balance is negative")
		}
		days, err := playRunway(ctx, tx, owner, cmd.GoalID, now)
		if err != nil {
			return err
		}
		if err = play.CheckRunwayStart(days, cmd.ExtraDays); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `INSERT INTO play_challenges(user_id,start_id,goal_id,kind,started_at,initial_days,extra_days)
 VALUES(?,?,?,'runway',?,?,?)`, owner, cmd.ID, cmd.GoalID, now, days, cmd.ExtraDays))
	}
	var sequence int64
	var target *int64
	err = tx.QueryRowContext(ctx, `SELECT sequence,amount FROM goal_targets WHERE user_id=? AND goal_id=? ORDER BY sequence DESC LIMIT 1`, owner, cmd.GoalID).Scan(&sequence, &target)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if sequence != cmd.TargetSequence {
		return savings.Conflict("STALE_VERSION", "target has changed")
	}
	if target == nil {
		return savings.Conflict("TARGET_REQUIRED", "set a goal target first")
	}
	if cmd.Action == "boss" {
		settings.BossGoalID = &cmd.GoalID
		return nil
	}
	if cmd.Deadline < domain.DateFromTime(now).String() {
		return domain.Validation("deadline", "date must be today or later")
	}
	return affected(tx.ExecContext(ctx, `INSERT INTO play_challenges(user_id,start_id,goal_id,kind,started_at,deadline,target)
 VALUES(?,?,?,'save',?,?,?)`, owner, cmd.ID, cmd.GoalID, now, cmd.Deadline, *target))
}
