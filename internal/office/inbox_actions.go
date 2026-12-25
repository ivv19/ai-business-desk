package office

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/knowledge"
)

func (a *App) setInboxPause(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := decode(w, r, &input); err != nil {
		respondError(w, err)
		return
	}
	if input.Paused == nil {
		respondError(w, badInput("请选择人工接手或恢复助手。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := setInboxPaused(ctx, tx, id, *input.Paused); err != nil {
		respondError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"owner_paused": *input.Paused})
}

func inboxPaused(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	var paused bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM office_inbox_pauses WHERE lead_id=$1)
		OR EXISTS(SELECT 1 FROM office_wechat_threads WHERE lead_id=$1 AND (owner_paused OR native_paused))`, id).Scan(&paused)
	return paused, err
}

func ensureInboxNotPaused(ctx context.Context, tx pgx.Tx, id string) error {
	paused, err := inboxPaused(ctx, tx, id)
	if err != nil {
		return err
	}
	if paused {
		return conflict("inbox_owner_paused", "本条会话由你接手，恢复助手后可使用助手回复。")
	}
	if stopped, err := stoppedInboxContact(ctx, tx, id); err != nil {
		return err
	} else if stopped {
		return conflict("inbox_do_not_contact", "客户要求停止联系。")
	}
	return nil
}

func stoppedInboxContact(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	var stopped bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM office_followup_signals WHERE lead_id=$1 AND kind='do_not_contact')`, id).Scan(&stopped)
	return stopped, err
}

func setInboxPaused(ctx context.Context, tx pgx.Tx, id string, paused bool) error {
	lead, err := loadReplyLead(ctx, tx, id, true)
	if err != nil {
		return err
	}
	var current, connected bool
	var reason string
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM office_inbox_pauses WHERE lead_id=$1),
		EXISTS(SELECT 1 FROM office_wechat_threads WHERE lead_id=$1),reason FROM office_inbox_threads WHERE lead_id=$1`, id).
		Scan(&current, &connected, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("没有找到这段对话。")
	}
	if err != nil {
		return err
	}
	if connected {
		return conflict("wechat_channel_control_required", "请在微信客服会话中管理接待状态。")
	}
	if paused == current {
		return nil
	}
	if paused && (reason == "closed" || reason == "do_not_contact") {
		return conflict("inbox_pause_unavailable", "该会话已结束或已停止联系。")
	}
	action, note := "inbox_resumed", "经营者已恢复助手接待。"
	if paused {
		action, note = "inbox_paused", "经营者已接手，助手暂停拟稿。"
		_, err = tx.Exec(ctx, `INSERT INTO office_inbox_pauses(lead_id) VALUES ($1)`, id)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM office_inbox_pauses WHERE lead_id=$1`, id)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload)
		VALUES ($1,$2,$3,'{}'::jsonb)`, id, action, note); err != nil {
		return err
	}
	if paused {
		_, err := tx.Exec(ctx, `DELETE FROM office_reply_jobs WHERE lead_id=$1`, id)
		return err
	}
	return enqueueResumedInboxReply(ctx, tx, lead)
}

func enqueueResumedInboxReply(ctx context.Context, tx pgx.Tx, lead Lead) error {
	// Run the normal projection before deciding whether an unanswered message needs a new job.
	if _, err := tx.Exec(ctx, `SET CONSTRAINTS office_inbox_refresh_on_event IMMEDIATE`); err != nil {
		return err
	}
	var reason string
	if err := tx.QueryRow(ctx, `SELECT reason FROM office_inbox_threads WHERE lead_id=$1`, lead.ID).Scan(&reason); err != nil {
		return err
	}
	if reason != "new_message" {
		return nil
	}
	latest, eventID, err := latestReplyInput(ctx, tx, lead.ID)
	if err != nil {
		return err
	}
	if eventID == 0 || (latest == "" && lead.SourceEvidence == "operator_recorded") {
		return nil
	}
	return enqueueInboxReply(ctx, tx, lead.ID, eventID)
}

func (a *App) markInboxSeen(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Through string `json:"through"`
	}
	if err := decode(w, r, &input); err != nil {
		respondError(w, err)
		return
	}
	through, err := strconv.ParseInt(input.Through, 10, 64)
	if err != nil || through < 1 {
		respondError(w, badInput("请选择已经看到的客户消息。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var version, incoming, seen int64
	// Keep the lock order used by the late event trigger.
	err = tx.QueryRow(ctx, `SELECT version FROM office_inbox_clock WHERE id FOR UPDATE`).Scan(&version)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT incoming_id,seen_id FROM office_inbox_threads WHERE lead_id=$1`, id).Scan(&incoming, &seen)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("没有找到这段对话。")
	}
	if err == nil && through > seen {
		var valid bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM office_lead_events WHERE lead_id=$1 AND id=$2
			AND action IN ('created','followup_customer_reply'))`, id, through).Scan(&valid)
		if err == nil && (!valid || through > incoming) {
			err = badInput("已读标记需要对应本对话中已加载的客户消息。")
		}
		if err == nil {
			version++
			_, err = tx.Exec(ctx, `UPDATE office_inbox_clock SET version=$1 WHERE id`, version)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE office_inbox_threads SET seen_id=$1,revision=$2 WHERE lead_id=$3`, through, version, id)
			seen = through
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unread": incoming > seen, "version": strconv.FormatInt(version, 10)})
}

type inboxSentRequest struct {
	DraftID    string `json:"draft_id"`
	RequestKey string `json:"request_key"`
}

func (a *App) recordInboxSent(w http.ResponseWriter, r *http.Request) {
	var input inboxSentRequest
	if err := decode(w, r, &input); err != nil {
		respondError(w, err)
		return
	}
	if !validKey(input.DraftID) {
		respondError(w, badInput("请提供已经审核且实际发出的回复草稿。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	status, encoded, err := a.once(ctx, "inbox-sent:"+id, input.RequestKey, input, func(tx pgx.Tx) (int, any, error) {
		lead, err := loadReplyLead(ctx, tx, id, true)
		if err != nil {
			return 0, nil, err
		}
		var connected bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM office_wechat_threads WHERE lead_id=$1)", id).Scan(&connected); err != nil {
			return 0, nil, err
		}
		if connected {
			return 0, nil, conflict("wechat_platform_receipt_required", "微信客服会话通过原渠道回执更新发送状态。")
		}
		var eventID int64
		result := func() (int, any, error) {
			return http.StatusOK, map[string]any{"recorded": true, "event_id": strconv.FormatInt(eventID, 10)}, nil
		}
		err = tx.QueryRow(ctx, `SELECT id FROM office_lead_events WHERE lead_id=$1
			AND action='inbox_reply_sent_manually' AND payload->>'draft_id'=$2`, id, input.DraftID).Scan(&eventID)
		if err == nil {
			return result()
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, err
		}
		draft, revision, err := loadReply(ctx, tx, id)
		if err != nil {
			return 0, nil, err
		}
		if draft == nil || draft.Status != "approved" || draft.ID != input.DraftID || lead.Status == "closed" {
			return 0, nil, conflict("reply_changed", "请确认当前已审核的回复后再记录已发送。")
		}
		if stopped, err := stoppedInboxContact(ctx, tx, id); err != nil {
			return 0, nil, err
		} else if stopped {
			return 0, nil, conflict("inbox_do_not_contact", "客户要求停止联系。")
		}
		if err := knowledge.Lock(ctx, tx, knowledge.DefaultScope); err != nil {
			return 0, nil, err
		}
		latest, inbound, inputCurrent, err := deriveReply(ctx, tx, lead, draft.modelSnapshot())
		if err != nil {
			return 0, nil, err
		}
		if !revision.Equal(lead.UpdatedAt) || !inputCurrent || !sameReplyBasis(draft.originalBasis(), latest) ||
			draft.InboundEventID != 0 && draft.InboundEventID != inbound {
			return 0, nil, conflict("reply_stale", "资料或客户消息已变化，请重新确认当前回复。")
		}
		err = tx.QueryRow(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload)
			VALUES ($1,'inbox_reply_sent_manually','经营者确认已发给客户。',$2) RETURNING id`,
			id, map[string]any{"draft_id": draft.ID, "reply": draft.Reply, "evidence_source": "operator_recorded"}).Scan(&eventID)
		if err != nil {
			return 0, nil, err
		}
		return result()
	})
	replyReceipt(w, status, encoded, err)
}
