package office

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type actionInput struct {
	RequestKey  string `json:"request_key"`
	Action      string `json:"action"`
	Note        string `json:"note"`
	ScheduledAt string `json:"scheduled_at"`
	Owner       string `json:"owner"`
	AmountMinor int64  `json:"amount_minor"`
	Source      string `json:"source"`
	OriginRef   string `json:"origin_ref"`
	ContentID   string `json:"content_id,omitempty"`
}

func allowedActions(lead Lead) []string {
	if lead.Status == "closed" {
		return []string{"attribute_content"}
	}
	actions := []string{"assign", "link_channel", "attribute_content"}
	switch lead.Status {
	case "new", "needs_info":
		actions = append(actions, "qualify", "needs_info", "handoff", "close")
	case "qualified", "cancelled":
		actions = append(actions, "schedule", "needs_info", "handoff", "close")
	case "handoff":
		actions = append(actions, "resume", "qualify", "close")
	case "scheduled":
		actions = append(actions, "schedule", "cancel", "complete")
	case "completed":
		switch lead.PilotStatus {
		case "none", "declined":
			actions = append(actions, "invite")
		case "invited":
			actions = append(actions, "accept", "decline")
		case "accepted":
			actions = append(actions, "activate", "decline")
		}
		if lead.AmountMinor == 0 {
			actions = append(actions, "payment")
		}
	}
	return actions
}

func (req *actionInput) normalize() error {
	if !trimField(&req.Action, 60) || !trimField(&req.Note, 2000) ||
		!trimField(&req.Owner, 100) || !trimField(&req.ScheduledAt, 60) ||
		!trimField(&req.OriginRef, 600) || !trimField(&req.ContentID, 120) {
		return badInput("操作内容过长，或包含无效字符。")
	}
	switch req.Action {
	case "qualify", "needs_info", "handoff", "resume", "cancel", "invite", "accept", "decline", "close":
		return nil
	case "assign":
		if req.Owner == "" {
			return badInput("请输入负责人。")
		}
	case "schedule":
		start, err := time.Parse(time.RFC3339, req.ScheduledAt)
		if err != nil || start.Year() < 2000 || start.Year() > 2200 {
			return badInput("请填写有效的预约日期和时间。")
		}
		req.ScheduledAt = start.UTC().Format(time.RFC3339Nano)
	case "complete":
		if req.Note == "" {
			return badInput("请填写实际交付的简要说明。")
		}
	case "activate":
		if req.Note == "" {
			return badInput("请记录经营者首次处理真实咨询的依据。")
		}
	case "payment":
		if req.AmountMinor <= 0 || req.AmountMinor > 1000000000 {
			return badInput("请按分填写有效实收金额。")
		}
	case "link_channel":
		source, ok := normalizeSource(req.Source)
		if !ok || source == "unknown" || req.Note == "" {
			return badInput("请填写承接渠道，以及客户主动选择或同意转接的依据。")
		}
		req.Source = source
	case "attribute_content":
		if req.Note == "" {
			return badInput("请填写内容关联或撤销的依据。")
		}
	default:
		return badInput("不支持该项操作。")
	}
	return nil
}

func (a *App) changeLead(w http.ResponseWriter, r *http.Request) {
	var req actionInput
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	if err := req.normalize(); err != nil {
		respondError(w, err)
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	status, body, err := a.once(ctx, "lead-action:"+id, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		lead, err := changeLead(ctx, tx, id, req)
		return http.StatusOK, lead, err
	})
	replyReceipt(w, status, body, err)
}

func changeLead(ctx context.Context, tx pgx.Tx, id string, req actionInput) (Lead, error) {
	if req.Action == "schedule" {
		if _, err := tx.Exec(ctx, calendarLockSQL); err != nil {
			return Lead{}, err
		}
	}
	lead, err := scanLead(tx.QueryRow(ctx, "SELECT "+leadColumns+" FROM office_leads WHERE id=$1 FOR UPDATE", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Lead{}, missing("没有找到该咨询。")
	}
	if err != nil {
		return Lead{}, err
	}
	if !slices.Contains(lead.AllowedActions, req.Action) {
		return Lead{}, conflict("invalid_transition", "当前状态无法完成这项操作，请刷新后重试。")
	}
	eventData := map[string]any{
		"previous_status": lead.Status, "previous_pilot_status": lead.PilotStatus,
		"previous_appointment_status": lead.AppointmentStatus,
	}
	if err := applyAction(ctx, tx, &lead, req, eventData); err != nil {
		return Lead{}, err
	}
	lead, err = scanLead(tx.QueryRow(ctx, `UPDATE office_leads SET owner=$2,status=$3,appointment_status=$4,
		pilot_status=$5,scheduled_at=$6,amount_minor=$7,content_id=$8,content_evidence=$9,updated_at=clock_timestamp()
		WHERE id=$1 RETURNING `+leadColumns, id, lead.Owner, lead.Status, lead.AppointmentStatus, lead.PilotStatus,
		lead.ScheduledAt, lead.AmountMinor, lead.ContentID, lead.ContentEvidence))
	if err != nil {
		return Lead{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		VALUES ($1,$2,$3,$4,clock_timestamp())`,
		id, req.Action, req.Note, eventData)
	return lead, err
}

func applyAction(ctx context.Context, tx pgx.Tx, lead *Lead, req actionInput, data map[string]any) error {
	switch req.Action {
	case "qualify":
		lead.Status = "qualified"
	case "needs_info", "resume":
		lead.Status = "needs_info"
	case "handoff":
		lead.Status = "handoff"
	case "assign":
		lead.Owner = req.Owner
		data["owner"] = req.Owner
	case "schedule":
		start, err := time.Parse(time.RFC3339Nano, req.ScheduledAt)
		if err != nil {
			return err
		}
		if err := ensureAvailable(ctx, tx, *lead, start); err != nil {
			return err
		}
		data["previous_time"] = lead.ScheduledAt
		data["scheduled_at"] = start
		lead.Status, lead.AppointmentStatus, lead.ScheduledAt = "scheduled", "scheduled", &start
	case "cancel":
		lead.Status, lead.AppointmentStatus = "cancelled", "cancelled"
	case "complete":
		lead.Status, lead.AppointmentStatus = "completed", "completed"
	case "invite":
		lead.PilotStatus = "invited"
	case "accept":
		lead.PilotStatus = "accepted"
	case "decline":
		lead.PilotStatus = "declined"
	case "activate":
		lead.PilotStatus = "activated"
	case "payment":
		lead.AmountMinor = req.AmountMinor
		data["amount_minor"] = req.AmountMinor
	case "close":
		lead.Status = "closed"
	case "link_channel":
		data["source"] = req.Source
		data["origin_ref"] = req.OriginRef
	case "attribute_content":
		return attributeContent(ctx, tx, lead, req.ContentID, data)
	}
	return nil
}

func attributeContent(ctx context.Context, tx pgx.Tx, lead *Lead, id string, data map[string]any) error {
	evidence := "unknown"
	if id != "" {
		var published bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM desk_content
			WHERE id=$1 AND data->>'status'='published' AND NULLIF(data->>'link','') IS NOT NULL)`, id).Scan(&published)
		if err != nil {
			return err
		}
		if !published {
			return conflict("content_not_published", "请使用已登记发布的内容编号。")
		}
		evidence = "operator_recorded"
	}
	data["previous_content_id"], data["previous_content_evidence"] = lead.ContentID, lead.ContentEvidence
	data["content_id"], data["content_evidence"] = id, evidence
	lead.ContentID, lead.ContentEvidence = id, evidence
	return nil
}

func ensureAvailable(ctx context.Context, tx pgx.Tx, lead Lead, start time.Time) error {
	end := start.Add(time.Duration(lead.Duration) * time.Minute)
	var overlaps bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM office_leads
		WHERE id<>$1 AND is_test=$2 AND appointment_status IN ('scheduled','completed')
		AND scheduled_at < $3 AND scheduled_at + duration * interval '1 minute' > $4
	)`, lead.ID, lead.IsTest, end, start).Scan(&overlaps)
	if err != nil {
		return err
	}
	if overlaps {
		return conflict("slot_unavailable", "该时段已被预约，请选择另一时段。")
	}
	if !lead.IsTest {
		blocked, err := manualCalendarOverlap(ctx, tx, start, end)
		if err != nil {
			return err
		}
		if blocked {
			return conflict("slot_unavailable", "该时段与你的工作日程冲突，请选择另一时段。")
		}
	}
	return nil
}
