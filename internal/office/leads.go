package office

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/intake"
	"pet-grooming-agent/internal/reception"
)

type Lead struct {
	ID                string          `json:"id"`
	Contact           string          `json:"contact"`
	Scenario          string          `json:"scenario"`
	Goal              string          `json:"goal"`
	PreferredTime     string          `json:"preferred_time"`
	Source            string          `json:"source"`
	SourceEvidence    string          `json:"source_evidence"`
	ContentID         string          `json:"content_id"`
	ContentEvidence   string          `json:"content_evidence"`
	OriginRef         string          `json:"origin_ref"`
	Owner             string          `json:"owner"`
	Status            string          `json:"status"`
	AppointmentStatus string          `json:"appointment_status"`
	PilotStatus       string          `json:"pilot_status"`
	ScheduledAt       *time.Time      `json:"scheduled_at"`
	Duration          int             `json:"duration"`
	ServiceVersion    int             `json:"service_version"`
	IsTest            bool            `json:"is_test"`
	AmountMinor       int64           `json:"amount_minor"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	AllowedActions    []string        `json:"allowed_actions"`
	Suggestion        string          `json:"suggestion"`
	IntakeDecision    intake.Decision `json:"intake_decision"`
}

type Event struct {
	Action    string          `json:"action"`
	Note      string          `json:"note"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

type leadInput struct {
	RequestKey    string `json:"request_key"`
	Contact       string `json:"contact"`
	Scenario      string `json:"scenario"`
	Goal          string `json:"goal"`
	PreferredTime string `json:"preferred_time"`
	Source        string `json:"source"`
	ContentID     string `json:"content_id"`
	OriginRef     string `json:"origin_ref"`
	IsTest        bool   `json:"is_test"`
}

type leadReceipt struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	PilotStatus string `json:"pilot_status"`
}

const leadColumns = `id,contact,scenario,goal,preferred_time,source,source_evidence,content_id,content_evidence,origin_ref,owner,status,
	appointment_status,pilot_status,scheduled_at,duration,service_version,is_test,amount_minor,created_at,updated_at`

type rowScanner interface {
	Scan(...any) error
}

func scanLead(row rowScanner) (Lead, error) {
	var lead Lead
	err := row.Scan(&lead.ID, &lead.Contact, &lead.Scenario, &lead.Goal, &lead.PreferredTime, &lead.Source, &lead.SourceEvidence,
		&lead.ContentID, &lead.ContentEvidence, &lead.OriginRef, &lead.Owner, &lead.Status, &lead.AppointmentStatus, &lead.PilotStatus,
		&lead.ScheduledAt, &lead.Duration, &lead.ServiceVersion, &lead.IsTest, &lead.AmountMinor, &lead.CreatedAt, &lead.UpdatedAt)
	if err != nil {
		return Lead{}, err
	}
	lead.AllowedActions = allowedActions(lead)
	lead.IntakeDecision = intake.Suggest(intake.Input{
		Status: lead.Status, AppointmentStatus: lead.AppointmentStatus,
		PilotStatus: lead.PilotStatus, Scenario: lead.Scenario, Goal: lead.Goal,
	})
	lead.Suggestion = lead.IntakeDecision.Message
	return lead, nil
}

func normalizeSource(value string) (string, bool) {
	switch source := strings.ToLower(strings.TrimSpace(value)); source {
	case "":
		return "unknown", true
	case "website":
		return "web", true
	case "unknown", "web", "douyin", "xiaohongshu", "wechat", "wechat_video", "qq", "referral", "ai", "other",
		"search", "manual", "invite", "content":
		return source, true
	default:
		return "", false
	}
}

func trimField(value *string, limit int) bool {
	*value = strings.TrimSpace(*value)
	return utf8.RuneCountInString(*value) <= limit && !strings.ContainsRune(*value, 0)
}

func (req *leadInput) normalize(owner bool) error {
	if !trimField(&req.Contact, 240) || !trimField(&req.Scenario, 2400) ||
		!trimField(&req.Goal, 1200) || !trimField(&req.PreferredTime, 240) ||
		!trimField(&req.ContentID, 120) || !trimField(&req.OriginRef, 600) {
		return badInput("输入内容过长，或包含无效字符。")
	}
	if req.Contact == "" || req.Scenario == "" {
		return badInput("请输入联系方式，以及你遇到的实际场景。")
	}
	source, ok := normalizeSource(req.Source)
	if !ok || (!owner && req.IsTest) {
		return badInput("入口来源或测试状态不受支持。")
	}
	req.Source = source
	return nil
}

func (a *App) publicCreateLead(w http.ResponseWriter, r *http.Request) {
	a.createLead(w, r, false)
}

func (a *App) ownerCreateLead(w http.ResponseWriter, r *http.Request) {
	a.createLead(w, r, true)
}

func (a *App) createLead(w http.ResponseWriter, r *http.Request, owner bool) {
	var req leadInput
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	if err := req.normalize(owner); err != nil {
		respondError(w, err)
		return
	}
	scope := "public-lead"
	if owner {
		scope = "owner-lead"
	}
	ctx := r.Context()
	status, response, err := a.once(ctx, scope, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		lead, err := insertLead(ctx, tx, req, owner)
		if err != nil {
			return 0, nil, err
		}
		if owner {
			return http.StatusCreated, lead, nil
		}
		return http.StatusCreated, leadReceipt{lead.ID, lead.Status, lead.PilotStatus}, nil
	})
	replyReceipt(w, status, response, err)
}

func insertLead(ctx context.Context, tx pgx.Tx, req leadInput, owner bool) (Lead, error) {
	var service *Service
	err := tx.QueryRow(ctx, "SELECT published FROM office_services WHERE id FOR SHARE").Scan(&service)
	if err != nil {
		return Lead{}, err
	}
	duration, serviceVersion := 30, 0
	if service != nil {
		duration, serviceVersion = service.Duration, service.Version
	} else if !owner {
		return Lead{}, missing("服务当前暂停接单。")
	}
	sourceEvidence := "unknown"
	if req.Source != "unknown" {
		sourceEvidence = "self_reported"
		if owner {
			sourceEvidence = "operator_recorded"
		}
	}
	contentEvidence := "unknown"
	if req.ContentID != "" {
		contentEvidence = "visitor_provided"
		if owner {
			contentEvidence = "operator_recorded"
		}
	}
	id, err := randomID()
	if err != nil {
		return Lead{}, err
	}
	lead, err := scanLead(tx.QueryRow(ctx, `INSERT INTO office_leads(id,contact,scenario,goal,preferred_time,source,
		content_id,origin_ref,duration,is_test,source_evidence,service_version,content_evidence)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING `+leadColumns,
		id, req.Contact, req.Scenario, req.Goal, req.PreferredTime, req.Source, req.ContentID, req.OriginRef,
		duration, req.IsTest, sourceEvidence, serviceVersion, contentEvidence))
	if err != nil {
		return Lead{}, err
	}
	requestedStop := !owner && reception.StopsContact(replyExcerpt(lead, ""))
	replyNeeded := !requestedStop && (lead.PreferredTime != "" || !isAcknowledgement(replyExcerpt(lead, "")))
	var eventID int64
	err = tx.QueryRow(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload) VALUES ($1,'created','',$2) RETURNING id`,
		id, map[string]any{"source": req.Source, "source_evidence": sourceEvidence, "content_id": req.ContentID, "content_evidence": contentEvidence,
			"origin_ref": req.OriginRef, "is_test": req.IsTest, "service_version": serviceVersion, "reply_needed": replyNeeded}).Scan(&eventID)
	if err == nil && !owner && replyNeeded {
		err = enqueueInboxReply(ctx, tx, id, eventID)
	}
	if err == nil && requestedStop {
		_, err = recordFollowupEvidence(ctx, tx, id, followupEventInput{Kind: "do_not_contact", Note: "客户在服务页要求停止联系。"},
			"self_reported", false)
	}
	return lead, err
}

func pagination(r *http.Request) (int, int, error) {
	offset := 0
	limit := 250
	for _, field := range []struct {
		param string
		value *int
		min   int
		max   int
	}{
		{"offset", &offset, 0, 50000}, {"limit", &limit, 1, 250},
	} {
		raw := r.URL.Query().Get(field.param)
		if raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < field.min || n > field.max {
				return 0, 0, badInput("分页范围无效。")
			}
			*field.value = n
		}
	}
	return offset, limit, nil
}

func (a *App) listLeads(w http.ResponseWriter, r *http.Request) {
	offset, limit, err := pagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	params := r.URL.Query()
	status := params.Get("status")
	switch status {
	case "", "new", "needs_info", "qualified", "handoff", "scheduled", "cancelled", "completed", "closed":
	default:
		respondError(w, badInput("线索状态筛选无效。"))
		return
	}
	source := params.Get("source")
	if source != "" {
		value, ok := normalizeSource(source)
		if !ok {
			respondError(w, badInput("线索来源筛选无效。"))
			return
		}
		source = value
	}
	search := params.Get("q")
	if !trimField(&search, 240) {
		respondError(w, badInput("搜索词无效。"))
		return
	}
	includeTests := true
	if value := params.Get("include_tests"); value != "" {
		on, err := strconv.ParseBool(value)
		if err != nil {
			respondError(w, badInput("测试线索筛选无效。"))
			return
		}
		includeTests = on
	}
	rows, err := a.pool.Query(r.Context(), `SELECT `+leadColumns+` FROM office_leads
		WHERE ($3::text = '' OR status = $3)
		AND ($4::text = '' OR source = $4)
		AND ($5::boolean OR NOT is_test)
		AND ($6::text = '' OR
			strpos(lower(contact), lower($6)) > 0 OR
			strpos(lower(scenario), lower($6)) > 0 OR
			strpos(lower(goal), lower($6)) > 0 OR
			strpos(lower(id), lower($6)) > 0 OR
			strpos(lower(owner), lower($6)) > 0)
		ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset, status, source, includeTests, search)
	if err != nil {
		respondError(w, err)
		return
	}
	defer rows.Close()
	leads := []Lead{}
	for rows.Next() {
		lead, err := scanLead(rows)
		if err != nil {
			respondError(w, err)
			return
		}
		leads = append(leads, lead)
	}
	if err := rows.Err(); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, leads)
}

func (a *App) summarizeLeads(w http.ResponseWriter, r *http.Request) {
	var summary struct {
		Pending   int64 `json:"pending"`
		Scheduled int64 `json:"scheduled"`
		Completed int64 `json:"completed"`
	}
	err := a.pool.QueryRow(r.Context(), `SELECT
		count(*) FILTER (WHERE status IN ('new','needs_info','qualified','handoff')),
		count(*) FILTER (WHERE status = 'scheduled'),
		count(*) FILTER (WHERE status = 'completed')
		FROM office_leads WHERE NOT is_test`).Scan(&summary.Pending, &summary.Scheduled, &summary.Completed)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
func (a *App) getLead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	id := r.PathValue("id")
	lead, err := scanLead(tx.QueryRow(ctx, "SELECT "+leadColumns+" FROM office_leads WHERE id=$1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("没有找到该咨询。")
	}
	if err != nil {
		respondError(w, err)
		return
	}
	rows, err := tx.Query(ctx, `SELECT action,note,payload,created_at FROM office_lead_events WHERE lead_id=$1 ORDER BY id`, id)
	if err != nil {
		respondError(w, err)
		return
	}
	events := []Event{}
	for rows.Next() {
		var event Event
		if err = rows.Scan(&event.Action, &event.Note, &event.Payload, &event.CreatedAt); err != nil {
			rows.Close()
			respondError(w, err)
			return
		}
		events = append(events, event)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		respondError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Lead   Lead    `json:"lead"`
		Events []Event `json:"events"`
	}{lead, events})
}
