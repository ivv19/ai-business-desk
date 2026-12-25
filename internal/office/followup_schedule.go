package office

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const followupScheduleSchema = `
CREATE TABLE IF NOT EXISTS office_followup_schedule (
	singleton boolean PRIMARY KEY CHECK (singleton),
	enabled boolean NOT NULL DEFAULT false,
	minute_of_day integer NOT NULL DEFAULT 600 CHECK (minute_of_day BETWEEN 0 AND 1439),
	next_run_at timestamptz,
	last_run_at timestamptz,
	CHECK (enabled = (next_run_at IS NOT NULL))
);
INSERT INTO office_followup_schedule(singleton) VALUES (true) ON CONFLICT DO NOTHING;
`

var followupLocation = time.FixedZone("Asia/Shanghai", 8*3600)

type followupSchedule struct {
	Enabled bool       `json:"enabled"`
	Time    string     `json:"local_time"`
	NextRun *time.Time `json:"next_run_at"`
	LastRun *time.Time `json:"last_run_at"`
}

const scheduleColumns = "enabled, minute_of_day, next_run_at, last_run_at"

func readFollowupSchedule(row pgx.Row) (followupSchedule, error) {
	var value followupSchedule
	var minutes int
	err := row.Scan(&value.Enabled, &minutes, &value.NextRun, &value.LastRun)
	value.Time = time.Date(2000, 1, 1, minutes/60, minutes%60, 0, 0, followupLocation).Format("15:04")
	return value, err
}

func (a *App) getFollowupSchedule(w http.ResponseWriter, r *http.Request) {
	state, err := readFollowupSchedule(a.pool.QueryRow(r.Context(),
		"SELECT "+scheduleColumns+" FROM office_followup_schedule WHERE singleton"))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func parseFollowupTime(value string) (int, error) {
	clock, err := time.Parse("15:04", value)
	if err != nil || clock.Format("15:04") != value {
		return 0, badInput("请选择有效的北京时间。")
	}
	return clock.Hour()*60 + clock.Minute(), nil
}

func nextFollowupRun(now time.Time, minute int) time.Time {
	local := now.In(followupLocation)
	next := time.Date(local.Year(), local.Month(), local.Day(), minute/60, minute%60, 0, 0, followupLocation)
	if !next.After(local) {
		next = next.AddDate(0, 0, 1)
	}
	for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
		next = next.AddDate(0, 0, 1)
	}
	return next.UTC()
}

func (a *App) setFollowupSchedule(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled bool   `json:"enabled"`
		Time    string `json:"local_time"`
	}
	if err := decode(w, r, &input); err != nil {
		respondError(w, err)
		return
	}
	minutes, err := parseFollowupTime(input.Time)
	if err != nil {
		respondError(w, err)
		return
	}
	var next *time.Time
	if input.Enabled {
		value := nextFollowupRun(time.Now(), minutes)
		next = &value
	}
	state, err := readFollowupSchedule(a.pool.QueryRow(r.Context(), `UPDATE office_followup_schedule
		SET next_run_at=CASE WHEN enabled AND $1 AND minute_of_day=$2 THEN next_run_at ELSE $3 END,
			enabled=$1, minute_of_day=$2 WHERE singleton RETURNING `+scheduleColumns, input.Enabled, minutes, next))
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (a *App) runScheduledFollowups(ctx context.Context, now time.Time) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var enabled bool
	var due *time.Time
	var minutes int
	if err := tx.QueryRow(ctx, `SELECT enabled, minute_of_day, next_run_at
		FROM office_followup_schedule WHERE singleton FOR UPDATE`).Scan(&enabled, &minutes, &due); err != nil {
		return err
	}
	if enabled && due != nil && !due.After(now) {
		if err := scanFollowups(ctx, tx, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE office_followup_schedule SET
			next_run_at=$1, last_run_at=$2 WHERE singleton`, nextFollowupRun(now, minutes), now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// RunFollowupSchedule checks the persisted schedule while the desk is open.
func (a *App) RunFollowupSchedule(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		run, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := a.runScheduledFollowups(run, time.Now().UTC())
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("scheduled follow-up scan failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
