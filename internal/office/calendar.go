package office

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	calendarZoneName = "Asia/Shanghai"
	calendarDate     = "2006-01-02"
	calendarMaxSpan  = 62 * 24 * time.Hour
	calendarLockSQL  = "SELECT pg_advisory_xact_lock(602109438)"
)

// Beijing time has a fixed UTC+8 offset over the supported calendar years.
var calendarZone = time.FixedZone(calendarZoneName, 8*60*60)

const calendarSchema = `
CREATE TABLE IF NOT EXISTS office_calendar_events (
	id text PRIMARY KEY,
	title text NOT NULL,
	start_at timestamptz NOT NULL,
	end_at timestamptz NOT NULL,
	all_day boolean NOT NULL,
	blocks_time boolean NOT NULL,
	notes text NOT NULL DEFAULT '',
	revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
	CHECK (end_at > start_at AND end_at <= start_at + interval '1488 hours')
);
CREATE INDEX IF NOT EXISTS office_calendar_events_start ON office_calendar_events (start_at);
`

func (a *App) migrateCalendar(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, calendarLockSQL); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, calendarSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *App) registerCalendar(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/owner/calendar", a.RequireOwner(a.listCalendar))
	mux.HandleFunc("POST /api/owner/calendar/events", a.RequireOwner(a.saveCalendarEvent))
	mux.HandleFunc("PUT /api/owner/calendar/events/{id}", a.RequireOwner(a.saveCalendarEvent))
	mux.HandleFunc("DELETE /api/owner/calendar/events/{id}", a.RequireOwner(a.deleteCalendarEvent))
}

type calendarEvent struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Title      string    `json:"title"`
	StartAt    time.Time `json:"start_at"`
	EndAt      time.Time `json:"end_at"`
	AllDay     bool      `json:"all_day"`
	BlocksTime bool      `json:"blocks_time"`
	Notes      string    `json:"notes"`
	LeadID     string    `json:"lead_id,omitempty"`
	Status     string    `json:"status"`
	Revision   int64     `json:"revision,omitempty"`
}

type calendarResult struct {
	From     string          `json:"from"`
	To       string          `json:"to"`
	Timezone string          `json:"timezone"`
	Events   []calendarEvent `json:"events"`
}

type calendarEventResult struct {
	Event calendarEvent `json:"event"`
}

type calendarEventInput struct {
	RequestKey string    `json:"request_key"`
	Title      string    `json:"title"`
	StartAt    time.Time `json:"start_at"`
	EndAt      time.Time `json:"end_at"`
	AllDay     bool      `json:"all_day"`
	BlocksTime bool      `json:"blocks_time"`
	Notes      string    `json:"notes"`
	Revision   int64     `json:"revision,omitempty"`
}

func (v *calendarEventInput) normalize() error {
	if !trimField(&v.Title, 120) || v.Title == "" {
		return badInput("请填写 120 字以内的日程标题。")
	}
	if !trimField(&v.Notes, 1000) {
		return badInput("日程备注限 1000 字以内。")
	}
	v.StartAt = v.StartAt.In(calendarZone).Truncate(time.Microsecond)
	v.EndAt = v.EndAt.In(calendarZone).Truncate(time.Microsecond)
	if !validCalendarSpan(v.StartAt, v.EndAt) {
		return badInput("请填写有效的起止时间，单条日程最长可设为 62 天。")
	}
	if v.AllDay && (!calendarMidnight(v.StartAt) || !calendarMidnight(v.EndAt)) {
		return badInput("全天日程的起止时间应为北京时间零点，结束日期为所选最后一天的次日。")
	}
	return nil
}

func validCalendarSpan(start, end time.Time) bool {
	return start.Year() >= 2000 && end.Year() <= 2200 && end.After(start) && end.Sub(start) <= calendarMaxSpan
}

func calendarMidnight(at time.Time) bool {
	return at.Hour() == 0 && at.Minute() == 0 && at.Second() == 0 && at.Nanosecond() == 0
}

const calendarManualColumns = `id,'manual'::text,title,start_at,end_at,all_day,blocks_time,notes,''::text,'planned'::text,revision`

func scanCalendarEvent(row pgx.Row) (calendarEvent, error) {
	var event calendarEvent
	err := row.Scan(&event.ID, &event.Kind, &event.Title, &event.StartAt, &event.EndAt, &event.AllDay, &event.BlocksTime,
		&event.Notes, &event.LeadID, &event.Status, &event.Revision)
	if err == nil {
		event.StartAt, event.EndAt = event.StartAt.In(calendarZone), event.EndAt.In(calendarZone)
	}
	return event, err
}

func (a *App) listCalendar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, startErr := time.ParseInLocation(calendarDate, q.Get("from"), calendarZone)
	end, endErr := time.ParseInLocation(calendarDate, q.Get("to"), calendarZone)
	if startErr != nil || endErr != nil || !validCalendarSpan(start, end) {
		respondError(w, badInput("请按 YYYY-MM-DD 指定起止日期，每次查看 1 至 62 天。"))
		return
	}
	rows, err := a.pool.Query(r.Context(), `SELECT `+calendarManualColumns+` FROM office_calendar_events
		WHERE start_at >= $1::timestamptz - interval '1488 hours' AND start_at < $2 AND end_at > $1
		UNION ALL
		SELECT 'appointment:' || id,'appointment',contact,scheduled_at,scheduled_at + duration * interval '1 minute',
			false,appointment_status='scheduled','',id,appointment_status,0::bigint
		FROM office_leads WHERE NOT is_test AND appointment_status IN ('scheduled','completed')
			AND scheduled_at >= $1::timestamptz - interval '8 hours' AND scheduled_at < $2
			AND scheduled_at + duration * interval '1 minute' > $1
		ORDER BY 4,6 DESC,1`, start, end)
	if err != nil {
		respondError(w, err)
		return
	}
	events := make([]calendarEvent, 0)
	for rows.Next() {
		event, err := scanCalendarEvent(rows)
		if err != nil {
			rows.Close()
			respondError(w, err)
			return
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendarResult{start.Format(calendarDate), end.Format(calendarDate), calendarZoneName, events})
}

func (a *App) saveCalendarEvent(w http.ResponseWriter, r *http.Request) {
	var req calendarEventInput
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	id := r.PathValue("id")
	if (r.Method == http.MethodPut && (!validKey(id) || req.Revision < 1)) || (id == "" && req.Revision != 0) {
		respondError(w, badInput("请使用当前日程编号和版本。"))
		return
	}
	if err := req.normalize(); err != nil {
		respondError(w, err)
		return
	}
	ctx := r.Context()
	status, body, err := a.once(ctx, "calendar-save:"+id, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		if _, err := tx.Exec(ctx, calendarLockSQL); err != nil {
			return 0, nil, err
		}
		if id != "" {
			if err := checkCalendarRevision(ctx, tx, id, req.Revision); err != nil {
				return 0, nil, err
			}
		}
		if req.BlocksTime {
			var busy bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM office_leads WHERE NOT is_test
				AND appointment_status='scheduled' AND scheduled_at >= $1::timestamptz - interval '8 hours'
				AND scheduled_at < $2 AND scheduled_at + duration * interval '1 minute' > $1)`, req.StartAt, req.EndAt).Scan(&busy)
			if err != nil {
				return 0, nil, err
			}
			if busy {
				return 0, nil, conflict("slot_unavailable", "该时段已有确认的客户预约。可调整时间，或将这条日程设为不占用档期。")
			}
		}
		return persistCalendarEvent(ctx, tx, id, req)
	})
	replyReceipt(w, status, body, err)
}

func persistCalendarEvent(ctx context.Context, tx pgx.Tx, id string, req calendarEventInput) (int, calendarEventResult, error) {
	status := http.StatusOK
	query := `UPDATE office_calendar_events SET title=$2,start_at=$3,end_at=$4,all_day=$5,blocks_time=$6,notes=$7,
		revision=revision+1 WHERE id=$1 RETURNING ` + calendarManualColumns
	if id == "" {
		var err error
		id, err = randomID()
		if err != nil {
			return 0, calendarEventResult{}, err
		}
		status = http.StatusCreated
		query = `INSERT INTO office_calendar_events(id,title,start_at,end_at,all_day,blocks_time,notes)
			VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING ` + calendarManualColumns
	}
	event, err := scanCalendarEvent(tx.QueryRow(ctx, query, id, req.Title, req.StartAt, req.EndAt, req.AllDay, req.BlocksTime, req.Notes))
	return status, calendarEventResult{event}, err
}

func checkCalendarRevision(ctx context.Context, tx pgx.Tx, id string, expected int64) error {
	var revision int64
	err := tx.QueryRow(ctx, "SELECT revision FROM office_calendar_events WHERE id=$1", id).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("没有找到可编辑的自建日程。")
	}
	if err != nil {
		return err
	}
	if revision != expected {
		return conflict("calendar_changed", "日程已更新，请刷新后重试。")
	}
	return nil
}

func (a *App) deleteCalendarEvent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RequestKey string `json:"request_key"`
		Revision   int64  `json:"revision"`
	}
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	id := r.PathValue("id")
	if !validKey(id) || req.Revision < 1 {
		respondError(w, badInput("请使用当前日程编号和版本。"))
		return
	}
	ctx := r.Context()
	status, body, err := a.once(ctx, "calendar-delete:"+id, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		if _, err := tx.Exec(ctx, calendarLockSQL); err != nil {
			return 0, nil, err
		}
		if err := checkCalendarRevision(ctx, tx, id, req.Revision); err != nil {
			return 0, nil, err
		}
		_, err := tx.Exec(ctx, "DELETE FROM office_calendar_events WHERE id=$1", id)
		return http.StatusOK, map[string]bool{"deleted": true}, err
	})
	replyReceipt(w, status, body, err)
}

func manualCalendarOverlap(ctx context.Context, tx pgx.Tx, start, end time.Time) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM office_calendar_events
		WHERE blocks_time AND start_at >= $1::timestamptz - interval '1488 hours' AND start_at < $2 AND end_at > $1)`, start, end).Scan(&busy)
	return busy, err
}
