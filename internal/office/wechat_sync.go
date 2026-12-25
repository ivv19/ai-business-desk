package office

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/reception"
	"pet-grooming-agent/internal/wechatkf"
)

const wechatJobBatch = 8

// RunWeChat runs the receive and send queues separately so a slow send cannot
// delay callback reads. Callback handlers themselves never wait on the provider.
func (a *App) RunWeChat(ctx context.Context) {
	if a.wechat == nil {
		return
	}
	var workers sync.WaitGroup
	for _, run := range []func(context.Context) error{a.runWeChatSyncBatch, a.runWeChatSendBatch} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			ticks := time.NewTicker(time.Second)
			defer ticks.Stop()
			for ctx.Err() == nil {
				wait, cancel := context.WithTimeout(ctx, 25*time.Second)
				err := run(wait)
				cancel()
				if err != nil && ctx.Err() == nil {
					// Provider errors or database errors can contain data that
					// should not appear in request logs. Queue states are stored separately.
					slog.Warn("wechat customer service work queue will be checked again")
				}
				select {
				case <-ctx.Done():
					return
				case <-ticks.C:
				}
			}
		}()
	}
	workers.Wait()
}

func (a *App) enqueueWeChatSync(ctx context.Context, event wechatkf.CallbackEvent) error {
	if a.wechat == nil || !a.wechat.client.Allows(event.OpenKFID) {
		return nil
	}
	_, err := a.pool.Exec(ctx, `INSERT INTO office_wechat_sync(account,callback_token,notified_at,ready_at)
		VALUES ($1,$2,$3,clock_timestamp()) ON CONFLICT (account) DO UPDATE SET
		callback_token=excluded.callback_token,notified_at=excluded.notified_at,ready_at=clock_timestamp(),
		revision=office_wechat_sync.revision+1,failures=0
		WHERE excluded.notified_at>office_wechat_sync.notified_at OR
			(excluded.notified_at=office_wechat_sync.notified_at
			AND excluded.callback_token<>office_wechat_sync.callback_token)`, event.OpenKFID, event.Token, event.CreatedAt)
	return err
}

type wechatSyncJob struct {
	Account, Cursor, Token string
	NotifiedAt             time.Time
	Revision               int64
	Failures               int
}

func (a *App) runWeChatSyncBatch(ctx context.Context) error {
	rows, err := a.pool.Query(ctx, `SELECT account,cursor,callback_token,notified_at,revision,failures
		FROM office_wechat_sync WHERE ready_at<=now() ORDER BY ready_at,account LIMIT $1`, wechatJobBatch)
	if err != nil {
		return err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[wechatSyncJob])
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if err := a.fetchWeChatSync(ctx, job); err != nil {
			if ctx.Err() != nil {
				return err
			}
			backoff := 1 << min(job.Failures+1, 6)
			_, err = a.pool.Exec(ctx, `UPDATE office_wechat_sync SET failures=failures+1,ready_at=clock_timestamp()+make_interval(secs=>$5::int)
				WHERE account=$1 AND cursor=$2 AND revision=$3 AND failures=$4`,
				job.Account, job.Cursor, job.Revision, job.Failures, backoff)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) fetchWeChatSync(ctx context.Context, job wechatSyncJob) error {
	if !a.wechat.client.Allows(job.Account) {
		_, err := a.pool.Exec(ctx, `UPDATE office_wechat_sync SET ready_at=NULL,callback_token=''
			WHERE account=$1 AND revision=$2`, job.Account, job.Revision)
		return err
	}
	token := job.Token
	if time.Since(job.NotifiedAt) >= 9*time.Minute {
		token = ""
	}
	page, err := a.wechat.client.Sync(ctx, job.Account, token, job.Cursor)
	if err != nil && token != "" && wechatkf.APIErrorCode(err) == 95007 {
		page, err = a.wechat.client.Sync(ctx, job.Account, "", job.Cursor)
	}
	if err != nil {
		return err
	}
	if page.HasMore && (page.NextCursor == "" || page.NextCursor == job.Cursor) {
		return errors.New("wechat sync cursor did not advance")
	}
	if page.NextCursor == "" {
		page.NextCursor = job.Cursor
	}
	return a.persistWeChatPage(ctx, job, page)
}

func (a *App) persistWeChatPage(ctx context.Context, job wechatSyncJob, page wechatkf.SyncPage) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var cursor string
	err = tx.QueryRow(ctx, "SELECT cursor FROM office_wechat_sync WHERE account=$1 FOR UPDATE", job.Account).Scan(&cursor)
	if err != nil {
		return err
	}
	if cursor != job.Cursor {
		return tx.Commit(ctx)
	}
	sort.SliceStable(page.Messages, func(i, j int) bool { return page.Messages[i].SentAt.Before(page.Messages[j].SentAt) })
	for _, message := range page.Messages {
		if err := a.persistWeChatMessage(ctx, tx, job.Account, message); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE office_wechat_sync SET cursor=$2,failures=0,
		ready_at=CASE WHEN revision<>$3 OR $4 THEN clock_timestamp() ELSE NULL END
		WHERE account=$1`, job.Account, page.NextCursor, job.Revision, page.HasMore)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *App) persistWeChatMessage(ctx context.Context, tx pgx.Tx, account string, message wechatkf.Message) error {
	if message.ID == "" || message.OpenKFID != account || message.SentAt.IsZero() ||
		message.SentAt.After(time.Now().Add(5*time.Minute)) {
		return nil
	}
	if message.Origin != 3 && message.Origin != 4 && message.Origin != 5 {
		return nil
	}
	if (message.Origin == 3 || message.Origin == 5) && message.ExternalUserID == "" {
		return nil
	}
	seen, err := tx.Exec(ctx, `INSERT INTO office_wechat_messages(account,message_id,origin,sent_at)
		VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, account, message.ID, message.Origin, message.SentAt)
	if err != nil || seen.RowsAffected() == 0 {
		return err
	}
	if message.Origin == 4 && message.Event == "msg_send_fail" {
		return a.recordWeChatFailure(ctx, tx, account, message)
	}
	if message.Origin == wechatkf.OriginEvent {
		if message.ExternalUserID == "" || message.Event != "session_status_change" &&
			(message.Event != "user_recall_msg" || message.RecallMsgID == "") {
			return nil
		}
	}

	thread, err := scanWeChatThread(tx.QueryRow(ctx, "SELECT "+wechatThreadCols+" FROM office_wechat_threads WHERE account=$1 AND customer=$2",
		account, message.ExternalUserID))
	text, supported := wechatText(message)
	if errors.Is(err, pgx.ErrNoRows) {
		if message.Origin == 4 {
			return nil
		}
		thread, err = a.createWeChatThread(ctx, tx, account, message, text, supported)
		if err != nil {
			return err
		}
		if message.Origin == 3 {
			return markWeChatMessageLead(ctx, tx, account, message.ID, thread.leadID)
		}
	} else if err != nil {
		return err
	}
	if _, err := loadReplyLead(ctx, tx, thread.leadID, true); err != nil {
		return err
	}
	thread, err = scanWeChatThread(tx.QueryRow(ctx, "SELECT "+wechatThreadCols+" FROM office_wechat_threads WHERE lead_id=$1", thread.leadID))
	if err != nil {
		return err
	}
	if err := markWeChatMessageLead(ctx, tx, account, message.ID, thread.leadID); err != nil {
		return err
	}
	switch message.Origin {
	case 3:
		return recordWeChatCustomer(ctx, tx, thread, message, text, supported)
	case 5:
		if err := setWeChatNativePause(ctx, tx, thread, message.SentAt, true); err != nil {
			return err
		}
		return addWeChatEvent(ctx, tx, thread.leadID, "wechat_operator", text, map[string]any{"occurred_at": message.SentAt})
	default:
		note := "微信客服的会话状态已变化，暂停工作台发送。"
		if message.Event == "user_recall_msg" {
			if _, err := tx.Exec(ctx, "UPDATE office_wechat_threads SET owner_paused=true WHERE lead_id=$1", thread.leadID); err != nil {
				return err
			}
			note = "客户在微信客服撤回了消息，暂停工作台发送。请在原会话核对。"
		} else {
			if message.ChangeType < 1 || message.ChangeType > 4 {
				return nil
			}
			// All four changes come from native staff actions, including
			// reclaiming a previously closed or transferred conversation.
			if err := setWeChatNativePause(ctx, tx, thread, message.SentAt, true); err != nil {
				return err
			}
		}
		return addWeChatEvent(ctx, tx, thread.leadID, "wechat_paused", note, map[string]any{"occurred_at": message.SentAt})
	}
}

func markWeChatMessageLead(ctx context.Context, tx pgx.Tx, account, messageID, leadID string) error {
	_, err := tx.Exec(ctx, "UPDATE office_wechat_messages SET lead_id=$3 WHERE account=$1 AND message_id=$2",
		account, messageID, leadID)
	return err
}

func (a *App) createWeChatThread(ctx context.Context, tx pgx.Tx, account string, message wechatkf.Message, text string, supported bool) (wechatThread, error) {
	digest := sha256.Sum256([]byte(account + "\x00" + message.ExternalUserID))
	contact := "微信访客 " + hex.EncodeToString(digest[:4])
	thread := wechatThread{account: account, customer: message.ExternalUserID, simulated: a.wechat.simulated}
	var err error
	if message.Origin == 3 {
		var lead Lead
		lead, err = insertLead(ctx, tx, leadInput{Contact: contact, Scenario: text, Source: "wechat", IsTest: thread.simulated}, true)
		if err != nil {
			return thread, err
		}
		thread.leadID = lead.ID
		thread.lastCustomerAt = &message.SentAt
		thread.ownerPaused = !supported
		var initialEvent int64
		needed := supported && !isAcknowledgement(text) && !reception.StopsContact(text)
		err = tx.QueryRow(ctx, `UPDATE office_lead_events SET payload=payload || $2::jsonb
			WHERE lead_id=$1 AND action='created' RETURNING id`, lead.ID,
			map[string]any{"evidence_source": "wechat_api", "occurred_at": message.SentAt,
				"reply_needed": needed, "unsupported": !supported}).Scan(&initialEvent)
		if err != nil {
			return thread, err
		}
		thread.lastCustomerEvent = &initialEvent
		if _, err := tx.Exec(ctx, "UPDATE office_leads SET source_evidence='self_reported' WHERE id=$1", lead.ID); err != nil {
			return thread, err
		}
		if needed {
			err = enqueueInboxReply(ctx, tx, lead.ID, initialEvent)
		} else if supported && reception.StopsContact(text) {
			_, err = recordFollowupEvidence(ctx, tx, lead.ID, followupEventInput{Kind: "do_not_contact", Note: "客户在微信客服中要求停止联系。"},
				"wechat_api", false)
		}
		if err != nil {
			return thread, err
		}
	} else {
		thread.leadID, err = randomID()
		if err != nil {
			return thread, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO office_leads(id,contact,scenario,goal,preferred_time,source,
			content_id,origin_ref,is_test,source_evidence) VALUES($1,$2,'','','','wechat','','',$3,'self_reported')`,
			thread.leadID, contact, thread.simulated)
		if err != nil {
			return thread, err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_wechat_threads(account,customer,lead_id,simulated,last_customer_at,last_customer_event,owner_paused)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, account, thread.customer, thread.leadID, thread.simulated,
		thread.lastCustomerAt, thread.lastCustomerEvent, thread.ownerPaused)
	if err == nil && !supported && message.Origin == 3 {
		err = addWeChatEvent(ctx, tx, thread.leadID, "wechat_paused", "请在原渠道查看客户消息，工作台发送已暂停。", nil)
	}
	return thread, err
}

func recordWeChatCustomer(ctx context.Context, tx pgx.Tx, thread wechatThread, message wechatkf.Message, text string, supported bool) error {
	newest := thread.lastCustomerAt == nil || !message.SentAt.Before(*thread.lastCustomerAt)
	stop := supported && newest && reception.StopsContact(text)
	occurredAt := message.SentAt
	if now := time.Now().UTC(); occurredAt.After(now) {
		occurredAt = now
	}
	result, err := recordFollowupEvidence(ctx, tx, thread.leadID,
		followupEventInput{Kind: "customer_reply", Note: text, OccurredAt: occurredAt.Format(time.RFC3339Nano)},
		"wechat_api", !newest || !supported || stop)
	if err != nil || !newest {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE office_wechat_threads SET last_customer_at=$2,last_customer_event=$3,
		owner_paused=owner_paused OR $4 WHERE lead_id=$1`, thread.leadID, message.SentAt, result.EventID, !supported)
	if err != nil {
		return err
	}
	if stop {
		_, err = recordFollowupEvidence(ctx, tx, thread.leadID, followupEventInput{Kind: "do_not_contact", Note: "客户在微信客服中要求停止联系。"},
			"wechat_api", false)
	} else if !supported {
		err = addWeChatEvent(ctx, tx, thread.leadID, "wechat_paused", "请在原渠道查看客户消息，工作台发送已暂停。", nil)
	}
	return err
}

func setWeChatNativePause(ctx context.Context, tx pgx.Tx, thread wechatThread, occurredAt time.Time, paused bool) error {
	_, err := tx.Exec(ctx, `UPDATE office_wechat_threads SET native_paused=$2,native_changed_at=$3
		WHERE lead_id=$1 AND (native_changed_at IS NULL OR native_changed_at<=$3)`, thread.leadID, paused, occurredAt)
	return err
}
