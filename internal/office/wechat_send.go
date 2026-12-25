package office

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/wechatkf"
)

type wechatSendReply struct {
	Status  string `json:"status"`
	DraftID string `json:"draft_id"`
}

func (a *App) queueWeChatSend(w http.ResponseWriter, r *http.Request) {
	var req inboxSentRequest
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	if !validKey(req.DraftID) {
		respondError(w, badInput("请选择已审核的当前回复。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	status, body, err := a.once(ctx, "wechat-send:"+id, req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		lead, err := loadReplyLead(ctx, tx, id, true)
		if err != nil {
			return 0, nil, err
		}
		var prior string
		err = tx.QueryRow(ctx, "SELECT status FROM office_wechat_outbox WHERE lead_id=$1 AND draft_id=$2", id, req.DraftID).Scan(&prior)
		if err == nil {
			return http.StatusOK, wechatSendReply{Status: prior, DraftID: req.DraftID}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, err
		}
		_, draft, err := a.validateWeChatSend(ctx, tx, lead, req.DraftID)
		if err != nil {
			return 0, nil, err
		}
		jobID, err := randomID()
		if err != nil {
			return 0, nil, err
		}
		change, err := tx.Exec(ctx, `INSERT INTO office_wechat_outbox(id,lead_id,draft_id,inbound_event_id,status)
			VALUES($1,$2,$3,$4,'queued') ON CONFLICT DO NOTHING`, jobID, lead.ID, draft.ID, draft.InboundEventID)
		if err != nil {
			return 0, nil, err
		}
		if change.RowsAffected() != 1 {
			return 0, nil, conflict("wechat_reply_exists", "这条客户来信已经有发送记录，请先核对原渠道。")
		}
		err = addWeChatEvent(ctx, tx, lead.ID, "wechat_queued", "经营者已确认，通过微信客服发送的回复正在排队。",
			map[string]any{"draft_id": draft.ID, "message_id": jobID})
		return http.StatusAccepted, wechatSendReply{Status: "queued", DraftID: draft.ID}, err
	})
	replyReceipt(w, status, body, err)
}

func (a *App) validateWeChatSend(ctx context.Context, tx pgx.Tx, lead Lead, draftID string) (wechatThread, *replyDraft, error) {
	thread, err := scanWeChatThread(tx.QueryRow(ctx, "SELECT "+wechatThreadCols+" FROM office_wechat_threads WHERE lead_id=$1", lead.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("这条咨询未接入微信客服。")
	}
	if err != nil {
		return thread, nil, err
	}
	if !a.wechatCanSend(thread) {
		return thread, nil, conflict("wechat_send_disabled", "当前微信客服账号未开启发送。")
	}
	if thread.ownerPaused || thread.nativePaused || lead.Status == "handoff" {
		return thread, nil, conflict("wechat_human_paused", "会话已由人工处理，工作台发送已暂停。")
	}
	if lead.Status == "closed" || lead.Status == "completed" {
		return thread, nil, conflict("wechat_conversation_closed", "会话已经结束。")
	}
	if thread.lastCustomerAt == nil || !time.Now().Before(thread.lastCustomerAt.Add(wechatReplyWindow)) {
		return thread, nil, conflict("wechat_window_closed", "微信客服当前回复时段已结束。")
	}
	draft, revision, err := loadReply(ctx, tx, lead.ID)
	if err != nil {
		return thread, nil, err
	}
	if draft == nil || draft.ID != draftID || draft.Status != "approved" || draft.Route == "handoff" || draft.Route == "no_reply" {
		return thread, nil, conflict("reply_changed", "发送前需要批准当前回复。")
	}
	if !revision.Equal(lead.UpdatedAt) || thread.lastCustomerEvent == nil || draft.InboundEventID != *thread.lastCustomerEvent {
		return thread, nil, conflict("reply_stale", "客户有新消息或咨询状态已经变化，请重新审核。")
	}
	if strings.TrimSpace(draft.Reply) == "" || len(draft.Reply) > maxApprovedReplyBytes || strings.ContainsRune(draft.Reply, 0) {
		return thread, nil, conflict("wechat_reply_text", "回复为空或超出微信客服文本长度限制。")
	}
	var used int
	var stopped bool
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM office_wechat_outbox WHERE lead_id=$1 AND attempted_at>=$2 AND status IN ('accepted','uncertain')) +
		(SELECT count(*) FROM office_wechat_messages WHERE lead_id=$1 AND sent_at>=$2 AND origin=5),
		EXISTS (SELECT 1 FROM office_followup_signals WHERE lead_id=$1 AND kind='do_not_contact')`,
		lead.ID, *thread.lastCustomerAt).Scan(&used, &stopped)
	if err != nil {
		return thread, nil, err
	}
	if stopped {
		return thread, nil, conflict("wechat_do_not_contact", "客户要求停止联系。")
	}
	if used >= 5 {
		return thread, nil, conflict("wechat_quota_used", "此微信客服时段的回复额度已用完。")
	}
	if err := knowledge.Lock(ctx, tx, knowledge.DefaultScope); err != nil {
		return thread, nil, err
	}
	latest, inbound, inputCurrent, err := deriveReply(ctx, tx, lead, draft.modelSnapshot())
	if err != nil {
		return thread, nil, err
	}
	if !inputCurrent || inbound != draft.InboundEventID || !sameReplyBasis(draft.originalBasis(), latest) {
		return thread, nil, conflict("reply_stale", "资料或咨询状态已经变化，请重新审核。")
	}
	return thread, draft, nil
}

type wechatOutboxJob struct {
	ID             string
	LeadID         string
	DraftID        string
	InboundEventID int64
}

func (a *App) runWeChatSendBatch(ctx context.Context) error {
	rows, err := a.pool.Query(ctx, `SELECT id,lead_id,draft_id,inbound_event_id FROM office_wechat_outbox
		WHERE status='queued' OR (status='sending' AND attempted_at<clock_timestamp()-interval '2 minutes')
		ORDER BY created_at,id LIMIT $1`, wechatJobBatch)
	if err != nil {
		return err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[wechatOutboxJob])
	if err != nil {
		return err
	}
	for _, job := range jobs {
		// Each reservation is durable before the provider call. A process
		// interruption never issues a second call with uncertain outcome.
		tag, err := a.pool.Exec(ctx, `UPDATE office_wechat_outbox SET status='sending',attempted_at=clock_timestamp()
			WHERE id=$1 AND status='queued'`, job.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if err := a.expireWeChatSend(ctx, job); err != nil {
				return err
			}
			continue
		}
		if err := a.dispatchWeChatSend(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) dispatchWeChatSend(ctx context.Context, job wechatOutboxJob) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	lead, err := loadReplyLead(ctx, tx, job.LeadID, true)
	if err != nil {
		return err
	}
	// Locks hold through the provider call. Once an inbound message or owner
	// pause is committed here, no older outbound request can start.
	thread, draft, err := a.validateWeChatSend(ctx, tx, lead, job.DraftID)
	if err != nil {
		var expected *apiError
		if !errors.As(err, &expected) {
			return err
		}
		return finishWeChatSend(ctx, tx, job, "cancelled", "", 0, expected.message, "")
	}
	// Verify live ownership before dispatch, including changes since the last callback.
	state, err := a.wechat.client.ServiceState(ctx, thread.account, thread.customer)
	if err != nil {
		return finishWeChatSend(ctx, tx, job, "failed", "", wechatkf.APIErrorCode(err),
			"未能核验原渠道会话状态，未提交发送。", "")
	}
	if state != 0 && state != 1 {
		if err := setWeChatNativePause(ctx, tx, thread, time.Now().UTC(), true); err != nil {
			return err
		}
		return finishWeChatSend(ctx, tx, job, "cancelled", "", 0, "原渠道已人工接手或会话已结束，未提交发送。", "")
	}
	providerID, err := a.wechat.client.Send(ctx, thread.account, thread.customer, job.ID, draft.Reply)
	if err == nil {
		return finishWeChatSend(ctx, tx, job, "accepted", providerID, 0, "", draft.Reply)
	}
	kind, code := wechatkf.SendFailure(err)
	if kind == "uncertain" {
		return finishWeChatSend(ctx, tx, job, "uncertain", "", code, "微信客服发送结果待核对，请先查看原会话。", "")
	}
	return finishWeChatSend(ctx, tx, job, "failed", "", code, "微信客服未接受发送请求，请在原渠道核对。", "")
}

func finishWeChatSend(ctx context.Context, tx pgx.Tx, job wechatOutboxJob, status, providerID string, code int, note, reply string) error {
	change, err := tx.Exec(ctx, `UPDATE office_wechat_outbox SET status=$2,provider_id=nullif($3,''),provider_code=nullif($4,0),
		accepted_at=CASE WHEN $2='accepted' THEN clock_timestamp() END WHERE id=$1 AND status='sending'`,
		job.ID, status, providerID, code)
	if err != nil {
		return err
	}
	if change.RowsAffected() == 1 {
		payload := map[string]any{"draft_id": job.DraftID, "message_id": job.ID, "inbound_event_id": job.InboundEventID}
		if reply != "" {
			payload["reply"] = reply
		}
		if err := addWeChatEvent(ctx, tx, job.LeadID, "wechat_"+status, note, payload); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (a *App) expireWeChatSend(ctx context.Context, job wechatOutboxJob) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := loadReplyLead(ctx, tx, job.LeadID, true); err != nil {
		return err
	}
	var expired bool
	if err := tx.QueryRow(ctx, `SELECT status='sending' AND attempted_at<clock_timestamp()-interval '2 minutes'
		FROM office_wechat_outbox WHERE id=$1`, job.ID).Scan(&expired); err != nil {
		return err
	}
	if !expired {
		return tx.Commit(ctx)
	}
	return finishWeChatSend(ctx, tx, job, "uncertain", "", 0, "发送中断，微信客服回复结果待核对。", "")
}

func (a *App) recordWeChatFailure(ctx context.Context, tx pgx.Tx, account string, message wechatkf.Message) error {
	if message.FailedMsgID == "" || message.ExternalUserID == "" {
		return nil
	}
	var job wechatOutboxJob
	err := tx.QueryRow(ctx, `SELECT o.id,o.lead_id,o.draft_id,o.inbound_event_id FROM office_wechat_outbox o
		JOIN office_wechat_threads t ON t.lead_id=o.lead_id
		WHERE t.account=$1 AND t.customer=$2 AND (o.provider_id=$3 OR o.id=$3)`,
		account, message.ExternalUserID, message.FailedMsgID).Scan(&job.ID, &job.LeadID, &job.DraftID, &job.InboundEventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := loadReplyLead(ctx, tx, job.LeadID, true); err != nil {
		return err
	}
	change, err := tx.Exec(ctx, `UPDATE office_wechat_outbox SET status='failed',provider_code=$2
		WHERE id=$1 AND status IN ('accepted','uncertain','sending')`, job.ID, message.FailureType)
	if err != nil || change.RowsAffected() == 0 {
		return err
	}
	if err := markWeChatMessageLead(ctx, tx, account, message.ID, job.LeadID); err != nil {
		return err
	}
	return addWeChatEvent(ctx, tx, job.LeadID, "wechat_failed", "微信客服随后返回发送失败。请在原渠道核对。",
		map[string]any{"draft_id": job.DraftID, "message_id": job.ID, "inbound_event_id": job.InboundEventID, "occurred_at": message.SentAt})
}
