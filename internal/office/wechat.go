package office

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/wechatkf"
)

const wechatReplyWindow = 48 * time.Hour

type wechatBridge struct {
	client    *wechatkf.Client
	allowSend bool
	simulated bool
}

// SetWeChat configures the adapter before registering routes and starting workers.
func (a *App) SetWeChat(client *wechatkf.Client, allowSend, simulated bool) {
	if client != nil {
		a.wechat = &wechatBridge{client: client, allowSend: allowSend, simulated: simulated}
	}
}

func (a *App) registerWeChat(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/owner/inbox/wechat", a.RequireOwner(a.wechatConnection))
	mux.HandleFunc("POST /api/owner/inbox/{id}/wechat/send", a.RequireOwner(a.queueWeChatSend))
	mux.HandleFunc("PUT /api/owner/inbox/{id}/wechat/pause", a.RequireOwner(a.setWeChatPause))
	if a.wechat != nil {
		callback := a.wechat.client.Callback(a.enqueueWeChatSync)
		mux.HandleFunc("GET /api/channels/wechat/callback", callback)
		mux.HandleFunc("POST /api/channels/wechat/callback", callback)
	}
}

func (a *App) wechatConnection(w http.ResponseWriter, _ *http.Request) {
	configured := a.wechat != nil
	writeJSON(w, http.StatusOK, map[string]bool{
		"configured": configured, "allow_send": configured && a.wechat.allowSend,
		"simulated": configured && a.wechat.simulated,
	})
}

type wechatThread struct {
	account, customer, leadID string
	simulated                 bool
	lastCustomerAt            *time.Time
	lastCustomerEvent         *int64
	ownerPaused, nativePaused bool
	nativeChangedAt           *time.Time
}

const wechatThreadCols = "account,customer,lead_id,simulated,last_customer_at,last_customer_event,owner_paused,native_paused,native_changed_at"

func scanWeChatThread(row pgx.Row) (wechatThread, error) {
	var value wechatThread
	err := row.Scan(&value.account, &value.customer, &value.leadID, &value.simulated, &value.lastCustomerAt,
		&value.lastCustomerEvent, &value.ownerPaused, &value.nativePaused, &value.nativeChangedAt)
	return value, err
}

type wechatConversation struct {
	Available    bool       `json:"available"`
	HumanPaused  bool       `json:"human_paused"`
	OwnerPaused  bool       `json:"owner_paused"`
	NativePaused bool       `json:"native_paused"`
	SendStatus   string     `json:"send_status,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	DraftID      string     `json:"draft_id,omitempty"`
	Simulated    bool       `json:"simulated"`
	AcceptedAt   *time.Time `json:"accepted_at,omitempty"`
}

func (a *App) readWeChatConversation(ctx context.Context, tx pgx.Tx, room inboxConversation, draft *replyDraft) (*wechatConversation, error) {
	thread, err := scanWeChatThread(tx.QueryRow(ctx, "SELECT "+wechatThreadCols+" FROM office_wechat_threads WHERE lead_id=$1", room.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &wechatConversation{Simulated: thread.simulated, HumanPaused: thread.ownerPaused || thread.nativePaused || room.Status == "handoff",
		OwnerPaused: thread.ownerPaused, NativePaused: thread.nativePaused}
	if draft != nil {
		err = tx.QueryRow(ctx, `SELECT status,draft_id,accepted_at FROM office_wechat_outbox WHERE lead_id=$1 AND draft_id=$2`,
			room.ID, draft.ID).Scan(&out.SendStatus, &out.DraftID, &out.AcceptedAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	switch {
	case !a.wechatCanSend(thread):
		out.Reason = "send_disabled"
	case out.HumanPaused:
		out.Reason = "human_paused"
	case room.Status == "closed" || room.Status == "completed" || room.Reason == "do_not_contact":
		out.Reason = "conversation_closed"
	case thread.lastCustomerAt == nil || !time.Now().Before(thread.lastCustomerAt.Add(wechatReplyWindow)):
		out.Reason = "window_closed"
	case draft != nil && (thread.lastCustomerEvent == nil || draft.InboundEventID != *thread.lastCustomerEvent):
		out.Reason = "newer_customer_message"
	default:
		out.Available = true
	}
	return out, nil
}

func (a *App) wechatCanSend(thread wechatThread) bool {
	return a.wechat != nil && a.wechat.allowSend && a.wechat.simulated == thread.simulated && a.wechat.client.Allows(thread.account)
}

func (a *App) setWeChatPause(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := decode(w, r, &input); err != nil {
		respondError(w, err)
		return
	}
	if input.Paused == nil {
		respondError(w, badInput("请选择暂停或恢复微信客服发送。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	lead, err := loadReplyLead(ctx, tx, id, true)
	if err == nil {
		var paused bool
		err = tx.QueryRow(ctx, "SELECT owner_paused FROM office_wechat_threads WHERE lead_id=$1", id).Scan(&paused)
		if errors.Is(err, pgx.ErrNoRows) {
			err = missing("没有找到已接入的微信客服会话。")
		}
		if err == nil && paused != *input.Paused {
			_, err = tx.Exec(ctx, "UPDATE office_wechat_threads SET owner_paused=$2 WHERE lead_id=$1", id, *input.Paused)
			if err == nil {
				action, note := "wechat_resumed", "经营者已解除本工作台的微信发送暂停。"
				if *input.Paused {
					action, note = "wechat_paused", "经营者已暂停本工作台发送微信回复。"
				}
				err = addWeChatEvent(ctx, tx, id, action, note, nil)
			}
			if err == nil && *input.Paused {
				_, err = tx.Exec(ctx, `DELETE FROM office_reply_jobs WHERE lead_id=$1`, id)
			} else if err == nil {
				err = enqueueResumedInboxReply(ctx, tx, lead)
			}
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"paused": *input.Paused})
}

func addWeChatEvent(ctx context.Context, tx pgx.Tx, leadID, action, message string, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	_, err := tx.Exec(ctx, "INSERT INTO office_lead_events(lead_id,action,note,payload) VALUES ($1,$2,$3,$4)", leadID, action, message, payload)
	return err
}

func wechatText(message wechatkf.Message) (string, bool) {
	text := strings.TrimSpace(message.Text)
	if message.Kind == "text" && text != "" && trimField(&text, 2000) && !strings.ContainsRune(text, 0) {
		return text, true
	}
	return "收到一条暂不支持预览的微信客服消息，请在原会话核对。", false
}
