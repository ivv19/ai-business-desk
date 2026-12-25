package studio

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type cadence struct {
	Channel      string     `json:"channel"`
	Enabled      bool       `json:"enabled"`
	TemplateID   string     `json:"template_id,omitempty"`
	IntervalDays int        `json:"interval_days,omitempty"`
	NextRunAt    *time.Time `json:"next_run_at,omitempty"`
	LastDraftID  string     `json:"last_draft_id,omitempty"`
	State        string     `json:"state"`
}

type cadenceInput struct {
	Enabled      *bool  `json:"enabled"`
	TemplateID   string `json:"template_id"`
	IntervalDays int    `json:"interval_days"`
	NextRunAt    string `json:"next_run_at"`
}

type cadenceQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

const cadenceColumns = `p.channel,p.enabled,p.template_id,p.interval_days,p.next_run_at,
	coalesce(p.last_draft_id,'')`

func scanCadence(row pgx.Row) (cadence, error) {
	var p cadence
	err := row.Scan(&p.Channel, &p.Enabled, &p.TemplateID, &p.IntervalDays, &p.NextRunAt, &p.LastDraftID)
	return p, err
}

func reviewState(status string, scheduled bool) string {
	switch {
	case status == "draft":
		return "waiting_for_review"
	case status == "approved" && !scheduled:
		return "waiting_for_schedule"
	default:
		return ""
	}
}

func cadenceState(p cadence, status string, scheduled bool, now time.Time) string {
	if !p.Enabled {
		return "disabled"
	}
	if state := reviewState(status, scheduled); state != "" {
		return state
	}
	if p.NextRunAt != nil && !p.NextRunAt.After(now) {
		return "due"
	}
	return "waiting"
}

func readCadences(ctx context.Context, db cadenceQueryer, channel string, now time.Time) ([]cadence, error) {
	rows, err := db.Query(ctx, `
		SELECT `+cadenceColumns+`,coalesce(d.data->>'status',''),d.data->>'scheduled_at' IS NOT NULL
		FROM desk_content_plans p LEFT JOIN desk_content d ON p.last_draft_id=d.id
		WHERE ($1='' OR p.channel=$1) ORDER BY p.channel`, channel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := make([]cadence, 0)
	for rows.Next() {
		var p cadence
		var lastStatus string
		var scheduled bool
		if err := rows.Scan(&p.Channel, &p.Enabled, &p.TemplateID, &p.IntervalDays, &p.NextRunAt, &p.LastDraftID,
			&lastStatus, &scheduled); err != nil {
			return nil, err
		}
		p.State = cadenceState(p, lastStatus, scheduled, now)
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

func (s *Studio) listCadence(w http.ResponseWriter, r *http.Request) {
	plans, err := readCadences(r.Context(), s.db, "", time.Now().UTC())
	if err != nil {
		fail(w, http.StatusInternalServerError, "内容生成计划暂时无法读取")
		return
	}
	reply(w, http.StatusOK, plans)
}

func (s *Studio) setCadence(w http.ResponseWriter, r *http.Request) {
	ctx, channel := r.Context(), r.PathValue("channel")
	var input cadenceInput
	if _, ok := formats[channel]; !ok || decode(w, r, &input) != nil || input.Enabled == nil {
		fail(w, http.StatusBadRequest, "请选择有效渠道和启用状态")
		return
	}
	if *input.Enabled {
		nextRunAt, err := time.Parse(time.RFC3339, input.NextRunAt)
		input.TemplateID = strings.TrimSpace(input.TemplateID)
		if err != nil || nextRunAt.Year() < 2000 || nextRunAt.Year() > 2200 ||
			input.TemplateID == "" || len(input.TemplateID) > 80 || strings.ContainsRune(input.TemplateID, 0) ||
			input.IntervalDays < 1 || input.IntervalDays > 90 {
			fail(w, http.StatusBadRequest, "请选择模板，填写 1 至 90 天的生成周期和有效的开始时间")
			return
		}
		tag, err := s.db.Exec(ctx, `
			INSERT INTO desk_content_plans (channel,enabled,template_id,interval_days,next_run_at)
			SELECT $1,true,id,$3,$4 FROM desk_content WHERE id=$2 AND data->>'channel'=$1
			ON CONFLICT (channel) DO UPDATE SET enabled=true, template_id=excluded.template_id,
			interval_days=excluded.interval_days, next_run_at=excluded.next_run_at`,
			channel, input.TemplateID, input.IntervalDays, nextRunAt.UTC())
		if err != nil {
			fail(w, http.StatusInternalServerError, "内容生成计划暂时无法保存")
			return
		}
		if tag.RowsAffected() == 0 {
			fail(w, http.StatusBadRequest, "请选择同一渠道已保存的内容作为模板")
			return
		}
	} else if _, err := s.db.Exec(ctx, `UPDATE desk_content_plans SET enabled=false WHERE channel=$1`, channel); err != nil {
		fail(w, http.StatusInternalServerError, "内容生成计划暂时无法暂停")
		return
	}
	plans, err := readCadences(ctx, s.db, channel, time.Now().UTC())
	if err != nil {
		fail(w, http.StatusInternalServerError, "内容生成计划暂时无法读取")
		return
	}
	if len(plans) == 0 {
		reply(w, http.StatusOK, cadence{Channel: channel, State: "disabled"})
		return
	}
	reply(w, http.StatusOK, plans[0])
}

// runDueCadence shares one locked transaction with the scheduler and manual runs.
// Keep only one generated draft per channel waiting for review or scheduling.
func (s *Studio) runDueCadence(ctx context.Context, now time.Time) ([]Draft, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `
		SELECT `+cadenceColumns+` FROM desk_content_plans p
		WHERE p.enabled AND p.next_run_at <= $1
		ORDER BY p.channel FOR UPDATE SKIP LOCKED`, now)
	if err != nil {
		return nil, err
	}
	plans, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cadence, error) {
		return scanCadence(row)
	})
	if err != nil {
		return nil, err
	}
	drafts := make([]Draft, 0)
	for _, p := range plans {
		if p.LastDraftID != "" {
			var status string
			var scheduled bool
			if err := tx.QueryRow(ctx, `SELECT data->>'status',data->>'scheduled_at' IS NOT NULL
				FROM desk_content WHERE id=$1 FOR UPDATE`, p.LastDraftID).Scan(&status, &scheduled); err != nil {
				return nil, err
			}
			if reviewState(status, scheduled) != "" {
				continue
			}
		}
		source, err := scan(tx.QueryRow(ctx, `SELECT data FROM desk_content WHERE id=$1`, p.TemplateID))
		if err != nil {
			return nil, err
		}
		if source.Channel != p.Channel {
			return nil, errors.New("content plan template channel mismatch")
		}
		draft, err := saveDraft(ctx, tx, generate(source.Brief, now))
		if err != nil {
			return nil, err
		}
		// Opening the app after an absence generates one draft, then resumes cadence.
		interval := time.Duration(p.IntervalDays) * 24 * time.Hour
		steps := now.Sub(*p.NextRunAt)/interval + 1
		nextRunAt := p.NextRunAt.Add(steps * interval)
		if _, err := tx.Exec(ctx, `UPDATE desk_content_plans SET next_run_at=$2,last_draft_id=$3
			WHERE channel=$1`, p.Channel, nextRunAt, draft.ID); err != nil {
			return nil, err
		}
		drafts = append(drafts, draft)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return drafts, nil
}

func (s *Studio) requestCadence(w http.ResponseWriter, r *http.Request) {
	if decode(w, r, &struct{}{}) != nil {
		fail(w, http.StatusBadRequest, "生成请求格式有误")
		return
	}
	items, err := s.runDueCadence(r.Context(), time.Now().UTC())
	if err != nil {
		fail(w, http.StatusInternalServerError, "计划草稿暂时无法生成")
		return
	}
	reply(w, http.StatusOK, items)
}

// RunCadence creates internal drafts while the desk is running.
func (s *Studio) RunCadence(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err := s.runDueCadence(runCtx, time.Now().UTC())
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("content cadence generation failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
