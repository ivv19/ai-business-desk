package office

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/knowledge"
)

type replyDraft struct {
	replyBasis
	ID             string            `json:"id"`
	LeadID         string            `json:"lead_id"`
	Status         string            `json:"status"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	BasisCurrent   bool              `json:"basis_current"`
	Actions        []string          `json:"actions"`
	ModelIntent    *replyModelIntent `json:"model_intent,omitempty"`
	InboundEventID int64             `json:"inbound_event_id,omitempty"`
	Automatic      bool              `json:"automatic,omitempty"`
	Edited         bool              `json:"edited,omitempty"`
	OriginalReply  string            `json:"original_reply,omitempty"`
	modelInputHash string
}

type storedReplyDraft struct {
	replyDraft
	ModelInputHash string `json:"model_input_hash,omitempty"`
}

func (d replyDraft) modelSnapshot() replyModelSnapshot {
	return replyModelSnapshot{Intent: d.ModelIntent, InputHash: d.modelInputHash, InboundEventID: d.InboundEventID}
}

func (d replyDraft) originalBasis() replyBasis {
	basis := d.replyBasis
	if d.Edited {
		basis.Reply = d.OriginalReply
	}
	return basis
}

type replyResponse struct {
	Draft *replyDraft `json:"draft"`
}

type replyRequest struct {
	RequestKey string `json:"request_key"`
}

type replyGenerateRequest struct {
	RequestKey string `json:"request_key"`
	UseModel   bool   `json:"use_model,omitempty"`
}

func replyGenerateScope(id string) string {
	return "inquiry-reply-generate:" + id
}

type replyReviewRequest struct {
	RequestKey  string  `json:"request_key"`
	DraftID     string  `json:"draft_id"`
	Note        string  `json:"note,omitempty"`
	EditedReply *string `json:"edited_reply,omitempty"`
}

const maxApprovedReplyBytes = 2048

func (r *replyReviewRequest) validateEdit(action string) error {
	if r.EditedReply == nil {
		return nil
	}
	if action != "approve" {
		return badInput("只能在批准时提交修改后的回复。")
	}
	normalized := strings.ReplaceAll(*r.EditedReply, "\r\n", "\n")
	text := strings.TrimSpace(normalized)
	if text == "" || len(text) > maxApprovedReplyBytes || !utf8.ValidString(normalized) ||
		strings.ContainsFunc(normalized, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }) {
		return badInput("修改后的回复需填写正文，最多 2048 个 UTF-8 字节，且不能包含控制字符。")
	}
	*r.EditedReply = text
	return nil
}

func loadReply(ctx context.Context, tx pgx.Tx, id string) (draft *replyDraft, revision time.Time, err error) {
	var raw []byte
	err = tx.QueryRow(ctx, "SELECT body,lead_revision FROM office_inquiry_replies WHERE lead_id=$1", id).
		Scan(&raw, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	var value storedReplyDraft
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, time.Time{}, err
	}
	value.replyDraft.modelInputHash = value.ModelInputHash
	return &value.replyDraft, revision, nil
}

func loadReplyLead(ctx context.Context, tx pgx.Tx, id string, lock bool) (Lead, error) {
	query := "SELECT " + leadColumns + " FROM office_leads WHERE id=$1"
	if lock {
		query += " FOR UPDATE"
	}
	lead, err := scanLead(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Lead{}, missing("没有找到该咨询。")
	}
	return lead, err
}

func deriveReply(ctx context.Context, tx pgx.Tx, lead Lead, snapshot replyModelSnapshot) (replyBasis, int64, bool, error) {
	facts, err := knowledge.Load(ctx, tx, knowledge.DefaultScope)
	if err != nil {
		return replyBasis{}, 0, false, err
	}
	latest, inboundID, err := latestReplyInput(ctx, tx, lead.ID)
	if err != nil {
		return replyBasis{}, 0, false, err
	}
	matchesEvent := snapshot.InboundEventID == 0 || snapshot.InboundEventID == inboundID
	var history []string
	if latest != "" {
		history, err = replyHistory(ctx, tx, lead.ID, inboundID)
		if err != nil {
			return replyBasis{}, 0, false, err
		}
		if len(history) < 11 {
			history = append([]string{lead.Scenario}, history...)
		}
	}
	if strings.HasPrefix(snapshot.InputHash, "local:") {
		snapshot.contextText = recentCreativeContext(history)
	}
	basis := conversationReply(lead, facts, latest, history, matchesEvent && snapshot.suggestsRawFiles(lead, latest))
	if matchesEvent {
		snapshot.assist(lead, latest, &basis)
	}
	if err := addCalendarEvidence(ctx, tx, lead, latest, &basis); err != nil {
		return replyBasis{}, 0, false, err
	}
	return basis, inboundID, matchesEvent && snapshot.applies(lead, latest), nil
}

func canHandoffReply(lead Lead) bool {
	if lead.AppointmentStatus == "scheduled" || lead.AppointmentStatus == "completed" {
		return false
	}
	return lead.Status == "handoff" || slices.Contains(allowedActions(lead), "handoff")
}

func setReplyActions(draft *replyDraft, lead Lead, isCurrent bool) {
	draft.BasisCurrent = isCurrent
	draft.Actions = []string{}
	if !isCurrent || draft.Status != "pending_review" || lead.Status == "closed" {
		return
	}
	if lead.Status != "handoff" && draft.Route != "handoff" {
		draft.Actions = append(draft.Actions, "approve")
	}
	if canHandoffReply(lead) {
		draft.Actions = append(draft.Actions, "handoff")
	}
}

func (a *App) getReply(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	lead, err := loadReplyLead(ctx, tx, id, false)
	if err != nil {
		respondError(w, err)
		return
	}
	draft, revision, err := loadReply(ctx, tx, id)
	if err != nil {
		respondError(w, err)
		return
	}
	if draft != nil {
		basis, _, inputCurrent, err := deriveReply(ctx, tx, lead, draft.modelSnapshot())
		if err != nil {
			respondError(w, err)
			return
		}
		setReplyActions(draft, lead, revision.Equal(lead.UpdatedAt) && inputCurrent && sameReplyBasis(draft.originalBasis(), basis))
		paused, err := inboxPaused(ctx, tx, id)
		if err != nil {
			respondError(w, err)
			return
		}
		stopped, err := stoppedInboxContact(ctx, tx, id)
		if err != nil {
			respondError(w, err)
			return
		}
		if paused || stopped {
			draft.Actions = []string{}
		} else if draft.BasisCurrent && draft.Status == "approved" {
			var pendingDelivery bool
			err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM office_inbox_threads
				WHERE lead_id=$1 AND reason='approved_unsent') AND NOT EXISTS(SELECT 1 FROM office_wechat_outbox
				WHERE lead_id=$1 AND draft_id=$2)`, id, draft.ID).Scan(&pendingDelivery)
			if err != nil {
				respondError(w, err)
				return
			}
			if pendingDelivery {
				draft.Actions = append(draft.Actions, "copy")
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, replyResponse{Draft: draft})
}

func (a *App) generateReply(w http.ResponseWriter, r *http.Request) {
	var req replyGenerateRequest
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	if !validKey(req.RequestKey) {
		respondError(w, badInput("缺少有效的请求编号，请重试。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	var receipt replyReceiptData
	var err error
	if req.UseModel {
		receipt, err = a.modelReply(ctx, id, req)
	} else {
		receipt, err = a.commitReply(ctx, id, req, replyModelSnapshot{})
	}
	replyReceipt(w, receipt.status, receipt.data, err)
}

func (a *App) commitReply(ctx context.Context, id string, req replyGenerateRequest, snapshot replyModelSnapshot) (replyReceiptData, error) {
	status, data, err := a.once(ctx, replyGenerateScope(id), req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		lead, err := loadReplyLead(ctx, tx, id, true)
		if err != nil {
			return 0, nil, err
		}
		if lead.Status == "closed" {
			return 0, nil, conflict("lead_closed", "该咨询已结束，请先核对办理状态。")
		}
		if err := ensureInboxNotPaused(ctx, tx, id); err != nil {
			return 0, nil, err
		}
		if err := knowledge.Lock(ctx, tx, knowledge.DefaultScope); err != nil {
			return 0, nil, err
		}
		basis, inboundID, inputCurrent, err := deriveReply(ctx, tx, lead, snapshot)
		if err != nil {
			return 0, nil, err
		}
		if !inputCurrent {
			return 0, nil, conflict("reply_input_changed", "客户消息已变化，请根据最新内容重新生成。")
		}
		existing, revision, err := loadReply(ctx, tx, id)
		if err != nil {
			return 0, nil, err
		}
		if existing != nil && revision.Equal(lead.UpdatedAt) && (existing.InboundEventID == 0 || existing.InboundEventID == inboundID) &&
			sameReplyBasis(existing.originalBasis(), basis) && existing.modelSnapshot().matches(snapshot) {
			setReplyActions(existing, lead, true)
			return http.StatusOK, replyResponse{Draft: existing}, nil
		}
		draft, err := createReplyDraft(ctx, tx, lead, basis, snapshot, inboundID, false)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, replyResponse{Draft: draft}, nil
	})
	return replyReceiptData{status: status, data: data}, err
}

func createReplyDraft(ctx context.Context, tx pgx.Tx, lead Lead, basis replyBasis, snapshot replyModelSnapshot, inboundID int64, automatic bool) (*replyDraft, error) {
	draftID, err := randomID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	draft := &replyDraft{
		replyBasis: basis, ID: draftID, LeadID: lead.ID, Status: "pending_review",
		CreatedAt: now, UpdatedAt: now, ModelIntent: snapshot.Intent, modelInputHash: snapshot.InputHash,
		InboundEventID: inboundID, Automatic: automatic,
	}
	note := "已生成待审核回复。"
	if basis.Route == "handoff" {
		note = "已标为需要人工核实。"
	}
	if basis.Route == "no_reply" {
		draft.Status = "no_reply"
		note = "客户已简单确认，无需撰写回复。"
	}
	setReplyActions(draft, lead, true)
	if err := saveReply(ctx, tx, draft, lead.UpdatedAt); err != nil {
		return nil, err
	}
	if err := replyEvent(ctx, tx, draft, "reply_drafted", note); err != nil {
		return nil, err
	}
	return draft, nil
}

func saveReply(ctx context.Context, tx pgx.Tx, draft *replyDraft, revision time.Time) error {
	raw, err := json.Marshal(storedReplyDraft{replyDraft: *draft, ModelInputHash: draft.modelInputHash})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_inquiry_replies(lead_id,lead_revision,body)
		VALUES ($1,$2,$3) ON CONFLICT (lead_id) DO UPDATE
		SET lead_revision=excluded.lead_revision,body=excluded.body`, draft.LeadID, revision, raw)
	return err
}

func replyEvent(ctx context.Context, tx pgx.Tx, draft *replyDraft, name, note string) error {
	payload := map[string]any{
		"draft_id": draft.ID, "route": draft.Route, "missing_fields": draft.MissingFields,
		"references": draft.References, "reply": draft.Reply,
		"inbound_event_id": draft.InboundEventID, "automatic": draft.Automatic,
	}
	if draft.ModelIntent != nil {
		payload["model_intent"] = draft.ModelIntent
	}
	if draft.Edited {
		payload["edited"] = true
		payload["original_reply"] = draft.OriginalReply
	}
	_, err := tx.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload)
		VALUES ($1,$2,$3,$4)`, draft.LeadID, name, note, payload)
	return err
}

func (a *App) reviewReply(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req replyReviewRequest
		if err := decode(w, r, &req); err != nil {
			respondError(w, err)
			return
		}
		if !validKey(req.DraftID) || !trimField(&req.Note, 2000) {
			respondError(w, badInput("请提供当前草稿编号及有效的审核说明。"))
			return
		}
		if err := req.validateEdit(action); err != nil {
			respondError(w, err)
			return
		}
		ctx, id := r.Context(), r.PathValue("id")
		status, data, err := a.once(ctx, "inquiry-reply-"+action+":"+id, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
			draft, err := completeReplyReview(ctx, tx, id, action, req)
			return http.StatusOK, replyResponse{Draft: draft}, err
		})
		replyReceipt(w, status, data, err)
	}
}

func completeReplyReview(ctx context.Context, tx pgx.Tx, leadID, action string, req replyReviewRequest) (*replyDraft, error) {
	lead, err := loadReplyLead(ctx, tx, leadID, true)
	if err != nil {
		return nil, err
	}
	if err := ensureInboxNotPaused(ctx, tx, leadID); err != nil {
		return nil, err
	}
	draft, revision, err := loadReply(ctx, tx, leadID)
	if err != nil {
		return nil, err
	}
	if draft == nil || draft.ID != req.DraftID {
		return nil, conflict("reply_changed", "待审草稿已变化，请重新打开审核。")
	}
	if lead.Status == "closed" || draft.Status != "pending_review" {
		return nil, conflict("reply_already_reviewed", "该草稿已处理或咨询已结束。")
	}
	if action == "handoff" && !canHandoffReply(lead) {
		return nil, conflict("reply_handoff_unavailable", "当前状态不能转入接待待办，请在预约或交付记录中处理。")
	}
	if err := knowledge.Lock(ctx, tx, knowledge.DefaultScope); err != nil {
		return nil, err
	}
	latest, _, inputCurrent, err := deriveReply(ctx, tx, lead, draft.modelSnapshot())
	if err != nil {
		return nil, err
	}
	if !revision.Equal(lead.UpdatedAt) || !inputCurrent || !sameReplyBasis(draft.originalBasis(), latest) {
		return nil, conflict("reply_stale", "资料或咨询状态已更新，请重新生成草稿。")
	}
	eventName, note := "reply_handoff", req.Note
	if action == "approve" {
		if lead.Status == "handoff" {
			return nil, conflict("lead_under_handoff", "本条咨询已由人工接手，请先恢复跟进。")
		}
		if draft.Route == "handoff" {
			return nil, conflict("reply_needs_handoff", "回复中的资料缺失或有冲突，请由本人核实后处理。")
		}
		draft.Status, eventName = "approved", "reply_approved"
		if req.EditedReply != nil && *req.EditedReply != draft.Reply {
			draft.Edited, draft.OriginalReply, draft.Reply = true, draft.Reply, *req.EditedReply
		}
		if note == "" && draft.Edited {
			note = "经营者修改后批准回复，等待发送。"
		} else if note == "" {
			note = "草稿审核通过，等待本人处理。"
		}
		setReplyActions(draft, lead, true)
		if lead.Status != "completed" {
			draft.Actions = append(draft.Actions, "copy")
		}
	} else {
		draft.Status = "handoff"
		if lead.Status != "handoff" {
			if note == "" {
				note = "草稿转给本人处理。"
			}
			lead, err = changeLead(ctx, tx, lead.ID, actionInput{Action: "handoff", Note: note})
			if err != nil {
				return nil, err
			}
		} else if note == "" {
			note = "草稿归入已有的人工接待待办。"
		}
		draft.Route = "handoff"
		revision = lead.UpdatedAt
		setReplyActions(draft, lead, true)
	}
	draft.UpdatedAt = time.Now().UTC()
	if err := saveReply(ctx, tx, draft, revision); err != nil {
		return nil, err
	}
	if err := replyEvent(ctx, tx, draft, eventName, note); err != nil {
		return nil, err
	}
	return draft, nil
}
