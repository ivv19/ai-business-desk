package office

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const followupActive = `NOT l.is_test AND l.status IN ('new','needs_info','qualified')
	AND l.appointment_status NOT IN ('scheduled','completed') AND l.pilot_status <> 'declined'
	AND NOT EXISTS (SELECT 1 FROM office_inbox_pauses paused WHERE paused.lead_id = l.id)
	AND NOT EXISTS (SELECT 1 FROM office_wechat_threads channel WHERE channel.lead_id = l.id
		AND (channel.owner_paused OR channel.native_paused))
	AND NOT EXISTS (SELECT 1 FROM office_followup_signals blocked
		WHERE blocked.lead_id = l.id AND blocked.kind = 'do_not_contact')`

const noPendingIntakeReply = `NOT EXISTS (
	SELECT 1 FROM office_inquiry_replies pending WHERE pending.lead_id = l.id
	AND pending.lead_revision = l.updated_at AND pending.body->>'status' = 'pending_review')`

type followupItem struct {
	ID              string    `json:"id"`
	LeadID          string    `json:"lead_id"`
	Contact         string    `json:"contact"`
	Reason          string    `json:"reason"`
	Evidence        string    `json:"evidence"`
	EvidenceEventID int64     `json:"evidence_event_id"`
	EvidenceAt      time.Time `json:"evidence_at"`
	DueAt           time.Time `json:"due_at"`
	Draft           string    `json:"draft"`
	CreatedAt       time.Time `json:"created_at"`
}

type followupResponse struct {
	Items []followupItem `json:"items"`
}

type followupQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func listFollowupDrafts(ctx context.Context, q followupQueryer) (followupResponse, error) {
	rows, err := q.Query(ctx, `SELECT d.id,l.id,l.contact,d.reason,e.note,d.evidence_event_id,s.occurred_at,
		d.due_at,d.draft,d.created_at FROM office_followup_drafts d
		JOIN office_leads l ON l.id = d.lead_id
		JOIN office_followup_signals s ON s.event_id = d.evidence_event_id
		JOIN office_lead_events e ON e.id = s.event_id
		WHERE d.cancelled_at IS NULL AND `+followupActive+" AND "+noPendingIntakeReply+`
		AND (d.reason <> 'quote_unanswered' OR s.occurred_at >= now() - interval '336 hours')
		ORDER BY d.reason,d.due_at,d.lead_id LIMIT 100`)
	if err != nil {
		return followupResponse{}, err
	}
	defer rows.Close()
	out := followupResponse{Items: []followupItem{}}
	for rows.Next() {
		var item followupItem
		err := rows.Scan(&item.ID, &item.LeadID, &item.Contact, &item.Reason, &item.Evidence, &item.EvidenceEventID,
			&item.EvidenceAt, &item.DueAt, &item.Draft, &item.CreatedAt)
		if err != nil {
			return followupResponse{}, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func (a *App) listFollowups(w http.ResponseWriter, r *http.Request) {
	items, err := listFollowupDrafts(r.Context(), a.pool)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

type followupCandidate struct {
	leadID  string
	eventID int64
	cycleID int64
	reason  string
	dueAt   time.Time
}

const followupCandidateSQL = `
SELECT l.id,trigger.event_id,COALESCE(inbound.event_id,0),trigger.reason,trigger.ready_at
FROM office_leads l
LEFT JOIN LATERAL (
	SELECT s.event_id,s.occurred_at FROM office_followup_signals s
	WHERE s.lead_id = l.id AND s.kind = 'customer_reply'
	ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 1
) inbound ON true
JOIN LATERAL (
	SELECT latest.event_id,
		CASE latest.kind WHEN 'callback_requested' THEN 'callback_due' ELSE 'quote_unanswered' END AS reason,
		COALESCE(latest.due_at,latest.occurred_at + interval '48 hours') AS ready_at
	FROM (
		SELECT DISTINCT ON (s.kind) s.event_id,s.kind,s.occurred_at,s.due_at
		FROM office_followup_signals s WHERE s.lead_id = l.id AND s.kind IN ('callback_requested','quote_sent')
		ORDER BY s.kind,s.occurred_at DESC,s.event_id DESC
	) latest
	WHERE (inbound.event_id IS NULL OR (latest.occurred_at,latest.event_id) > (inbound.occurred_at,inbound.event_id))
	AND (
		(latest.kind = 'callback_requested' AND latest.due_at <= $1)
		OR (latest.kind = 'quote_sent' AND latest.occurred_at BETWEEN $1::timestamptz - interval '336 hours'
			AND $1::timestamptz - interval '48 hours')
	)
	ORDER BY reason,ready_at,latest.event_id LIMIT 1
) trigger ON true
WHERE ($2 = '' OR l.id = $2) AND ` + followupActive + " AND " + noPendingIntakeReply + `
	AND NOT EXISTS (SELECT 1 FROM office_followup_drafts prior WHERE prior.lead_id = l.id
		AND (prior.cancelled_at IS NULL OR prior.cycle_event_id = COALESCE(inbound.event_id,0)
				OR prior.evidence_event_id = trigger.event_id))
ORDER BY trigger.reason,trigger.ready_at,l.id LIMIT $3
`

func findFollowupCandidates(ctx context.Context, tx pgx.Tx, now time.Time, leadID string, limit int) ([]followupCandidate, error) {
	rows, err := tx.Query(ctx, followupCandidateSQL, now, leadID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []followupCandidate
	for rows.Next() {
		var c followupCandidate
		if err := rows.Scan(&c.leadID, &c.eventID, &c.cycleID, &c.reason, &c.dueAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type followupScanInput struct {
	RequestKey string `json:"request_key"`
	Style      string `json:"style,omitempty"`
}

func (a *App) scanFollowups(w http.ResponseWriter, r *http.Request) {
	var in followupScanInput
	if err := decode(w, r, &in); err != nil {
		respondError(w, err)
		return
	}
	switch in.Style {
	case "", "consultative", "case_example", "direct":
	default:
		respondError(w, badInput("跟进话术风格无效。"))
		return
	}
	ctx := r.Context()
	status, body, err := a.once(ctx, "followup-scan", in.RequestKey, in, func(tx pgx.Tx) (int, any, error) {
		if err := scanFollowupsWithStyle(ctx, tx, time.Now().UTC(), in.Style); err != nil {
			return 0, nil, err
		}
		items, err := listFollowupDrafts(ctx, tx)
		return http.StatusOK, items, err
	})
	replyReceipt(w, status, body, err)
}

func scanFollowups(ctx context.Context, tx pgx.Tx, now time.Time) error {
	return scanFollowupsWithStyle(ctx, tx, now, "")
}

func scanFollowupsWithStyle(ctx context.Context, tx pgx.Tx, now time.Time, style string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109440)"); err != nil {
		return err
	}
	candidates, err := findFollowupCandidates(ctx, tx, now, "", followupBatchSize)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		// Other lead actions and inbound recording lock this same row. Re-read
		// eligibility after waiting for the lock before creating the draft.
		if _, err := loadReplyLead(ctx, tx, candidate.leadID, true); err != nil {
			return err
		}
		current, err := findFollowupCandidates(ctx, tx, now, candidate.leadID, 1)
		if err != nil {
			return err
		}
		if len(current) == 1 && current[0] == candidate {
			if err := createFollowupDraft(ctx, tx, candidate, now, style); err != nil {
				return err
			}
		}
	}
	return nil
}

func followupWording(reason, style string) string {
	opening := "您好，想跟进一下上次的报价。"
	fallback := "您好，想确认一下您对上次的报价还有什么疑问。如果仍有需要，我可以和您确认下一步。"
	if reason == "callback_due" {
		opening = "您好，之前约好这个时间再沟通。"
		fallback = "您好，上次您提到这个时间方便再沟通。请问现在方便确认需求和下一步吗？"
	}
	switch style {
	case "consultative":
		return opening + "您目前最想确认哪一项？可以告诉我您的需求或顾虑，我会先帮您理清可选方案。"
	case "case_example":
		return opening + "如果您想看看同类参考，我可以先确认有没有合适的案例。您最想了解哪部分？"
	case "direct":
		return opening + "您还需要继续安排吗？如果需要，请告诉我方便的时间，我来确认下一步。"
	default:
		return fallback
	}
}

func createFollowupDraft(ctx context.Context, tx pgx.Tx, c followupCandidate, now time.Time, style string) error {
	id, err := randomID()
	if err != nil {
		return err
	}
	draft := followupWording(c.reason, style)
	note := "实际报价发出满 48 小时，暂无新回复。"
	if c.reason == "callback_due" {
		note = "客户约定的回访时间已到。"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO office_followup_drafts
		(id,lead_id,evidence_event_id,cycle_event_id,reason,due_at,draft,created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, c.leadID, c.eventID, c.cycleID, c.reason, c.dueAt, draft, now); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		VALUES ($1,'followup_drafted',$2,$3,$4)`, c.leadID, note, map[string]any{
		"draft_id": id, "reason": c.reason, "evidence_event_id": c.eventID, "due_at": c.dueAt, "style": style,
	}, now)
	return err
}

type followupResolveInput struct {
	RequestKey string `json:"request_key"`
	Note       string `json:"note,omitempty"`
}

func (a *App) resolveFollowup(disposition string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in followupResolveInput
		if err := decode(w, r, &in); err != nil {
			respondError(w, err)
			return
		}
		if !trimField(&in.Note, 2000) || (disposition == "sent_manually" && in.Note == "") {
			respondError(w, badInput("请记录实际手动发出的沟通内容或凭据。"))
			return
		}
		ctx, id := r.Context(), r.PathValue("id")
		status, body, err := a.once(ctx, "followup-"+disposition+":"+id, in.RequestKey, in, func(tx pgx.Tx) (int, any, error) {
			err := resolveFollowup(ctx, tx, id, disposition, in.Note)
			return http.StatusOK, map[string]string{"id": id, "status": disposition}, err
		})
		replyReceipt(w, status, body, err)
	}
}

func resolveFollowup(ctx context.Context, tx pgx.Tx, id, disposition, note string) error {
	var leadID string
	err := tx.QueryRow(ctx, "SELECT lead_id FROM office_followup_drafts WHERE id = $1", id).Scan(&leadID)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("没有找到该跟进草稿。")
	}
	if err != nil {
		return err
	}
	if _, err := loadReplyLead(ctx, tx, leadID, true); err != nil {
		return err
	}
	now := time.Now().UTC()
	if disposition == "sent_manually" {
		var eligible bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM office_followup_drafts d
			JOIN office_leads l ON l.id = d.lead_id
			JOIN office_followup_signals signal ON signal.event_id = d.evidence_event_id
			WHERE d.id = $1 AND d.cancelled_at IS NULL AND `+followupActive+" AND "+noPendingIntakeReply+`
			AND (d.reason <> 'quote_unanswered' OR signal.occurred_at >= $2::timestamptz - interval '336 hours')
		)`, id, now).Scan(&eligible)
		if err != nil {
			return err
		}
		if !eligible {
			return conflict("followup_stale", "该跟进草稿已撤销或当前状态有变化，请刷新。")
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE office_followup_drafts SET cancelled_at = $2
		WHERE id = $1 AND cancelled_at IS NULL`, id, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("followup_closed", "该跟进草稿已处理或撤销，请刷新。")
	}
	if note == "" {
		note = "本人忽略本轮跟进。"
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		VALUES ($1,$2,$3,$4,$5)`, leadID, "followup_"+disposition, note,
		map[string]any{"draft_id": id, "evidence_source": "operator_recorded"}, now)
	return err
}
