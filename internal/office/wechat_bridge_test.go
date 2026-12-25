package office

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/wechatkf"
)

func checkWeChatInboxOutcome(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app *App, call func(string, string, any, int, any)) {
	t.Helper()
	const account, external = "wk_regression", "wm_regression"
	editedText := "我先帮您查周六上午的档期，有结果再回复。"
	var sends atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			fmt.Fprint(w, `{"errcode":0,"access_token":"fixture-access-token","expires_in":7200}`)
		case "/cgi-bin/kf/service_state/get":
			fmt.Fprint(w, `{"errcode":0,"service_state":1}`)
		case "/cgi-bin/kf/send_msg":
			var input struct {
				Account string `json:"open_kfid"`
				To      string `json:"touser"`
				Text    struct {
					Content string `json:"content"`
				} `json:"text"`
			}
			sends.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Account != account || input.To != external || input.Text.Content != editedText {
				t.Errorf("platform received wrong approved message: %+v (%v)", input, err)
			}
			fmt.Fprint(w, `{"errcode":0,"msgid":"provider-receipt-1"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()
	client, err := wechatkf.New(wechatkf.Config{
		CorpID: "ww_regression", Secret: "fixture-secret", Token: "fixture-token",
		EncodingAESKey: base64.RawStdEncoding.EncodeToString(make([]byte, 32)), OpenKFIDs: []string{account},
		APIBaseURL: provider.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	app.SetWeChat(client, true, true)
	addMessage := func(message wechatkf.Message) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := app.persistWeChatMessage(ctx, tx, account, message); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Add(-time.Minute)
	oldMessage := wechatkf.Message{ID: "old_customer", OpenKFID: account, ExternalUserID: external,
		Kind: "text", Text: "周六上午有档期吗？", Origin: wechatkf.OriginCustomer, SentAt: now}
	addMessage(oldMessage)
	addMessage(oldMessage)
	var oldEvent int64
	var leadID string
	err = pool.QueryRow(ctx, `SELECT lead_id,last_customer_event FROM office_wechat_threads WHERE account=$1 AND customer=$2`,
		account, external).Scan(&leadID, &oldEvent)
	if err != nil {
		t.Fatal(err)
	}
	detail := "/api/owner/inbox/" + leadID
	reply := "/api/owner/leads/" + leadID + "/reply"
	var draft replyResponse
	call(http.MethodPost, reply, replyGenerateRequest{RequestKey: "wechat-test-generate"}, 200, &draft)
	call(http.MethodPost, reply+"/approve", replyReviewRequest{RequestKey: "wechat-test-approve", DraftID: draft.Draft.ID, EditedReply: &editedText}, 200, nil)
	var approved replyResponse
	call(http.MethodGet, reply, nil, 200, &approved)
	if approved.Draft == nil || approved.Draft.Reply != editedText || !slices.Contains(approved.Draft.Actions, "copy") {
		t.Fatalf("the current unsent WeChat draft should provide its approved copy: %+v", approved.Draft)
	}
	request := inboxSentRequest{RequestKey: "wechat-test-send", DraftID: draft.Draft.ID}
	call(http.MethodPost, detail+"/sent", request, 409, nil)
	call(http.MethodPost, detail+"/wechat/send", request, 202, nil)
	call(http.MethodGet, reply, nil, 200, &approved)
	if approved.Draft == nil || slices.Contains(approved.Draft.Actions, "copy") {
		t.Fatal("copy permission survived queuing the WeChat reply")
	}
	request.RequestKey = "wechat-test-send-again"
	call(http.MethodPost, detail+"/wechat/send", request, 200, nil)
	defer func() { app.wechat = nil }()
	if err := app.runWeChatSendBatch(ctx); err != nil {
		t.Fatal(err)
	}
	var sentEvent int64
	if err := pool.QueryRow(ctx, `SELECT inbound_event_id FROM office_wechat_outbox WHERE draft_id=$1`, draft.Draft.ID).Scan(&sentEvent); err != nil {
		t.Fatal(err)
	}

	var result inboxDetail
	call(http.MethodGet, detail, nil, 200, &result)
	if result.WeChat == nil || !result.WeChat.Simulated || result.WeChat.SendStatus != "accepted" ||
		result.Conversation.Reason != "wechat_accepted" || result.Conversation.Queue != "handled" {
		t.Fatalf("unexpected accepted outcome: %+v / %+v", result.WeChat, result.Conversation)
	}
	var originalCount int
	for _, msg := range result.Messages {
		if msg.Role == "customer" {
			originalCount++
		}
	}
	if originalCount != 1 || sentEvent != oldEvent || sends.Load() != 1 || !slices.ContainsFunc(result.Messages, func(m inboxMessage) bool {
		return m.Status == "wechat_accepted" && m.Text == editedText
	}) {
		t.Fatalf("callback dedup, inbound binding or edited receipt failed: %d / %d / %+v", originalCount, sentEvent, result.Messages)
	}

	addMessage(wechatkf.Message{ID: "new_customer", OpenKFID: account, ExternalUserID: external,
		Kind: "text", Text: "更想约周日下午。", Origin: wechatkf.OriginCustomer, SentAt: now.Add(time.Second)})
	addMessage(wechatkf.Message{ID: "late_receipt", OpenKFID: account, ExternalUserID: external,
		Kind: "event", Event: "msg_send_fail", FailedMsgID: "provider-receipt-1",
		FailureType: 10, Origin: wechatkf.OriginEvent, SentAt: now.Add(2 * time.Second)})
	result = inboxDetail{}
	call(http.MethodGet, detail, nil, 200, &result)
	if result.Conversation.Reason != "new_message" || result.WeChat == nil || result.WeChat.SendStatus != "failed" ||
		result.WeChat.Available {
		t.Fatalf("old send outcome changed the new request or old draft became eligible: %+v / %+v", result.WeChat, result.Conversation)
	}

	addMessage(wechatkf.Message{ID: "human", OpenKFID: account, ExternalUserID: external,
		Kind: "text", Text: "我来核实营业时间。", Origin: wechatkf.OriginServicer, SentAt: now.Add(3 * time.Second)})
	result = inboxDetail{}
	call(http.MethodGet, detail, nil, 200, &result)
	if result.WeChat == nil || !result.WeChat.NativePaused || result.WeChat.Available || result.Conversation.Reason != "handoff" {
		t.Fatalf("native operator did not stop this desk from sending: %+v / %+v", result.WeChat, result.Conversation)
	}
	addMessage(wechatkf.Message{ID: "native-reclaims", OpenKFID: account, ExternalUserID: external,
		Kind: "event", Event: "session_status_change", ChangeType: 4, Origin: wechatkf.OriginEvent, SentAt: now.Add(4 * time.Second)})
	addMessage(wechatkf.Message{ID: "native-recalls", OpenKFID: account, ExternalUserID: external,
		Kind: "event", Event: "user_recall_msg", RecallMsgID: "new_customer", Origin: wechatkf.OriginEvent, SentAt: now.Add(5 * time.Second)})
	result = inboxDetail{}
	call(http.MethodGet, detail, nil, 200, &result)
	if result.WeChat == nil || !result.WeChat.NativePaused || !result.WeChat.OwnerPaused || result.WeChat.Available {
		t.Fatalf("native reclaim/recall resumed automated send: %+v", result.WeChat)
	}
}

func checkWeChatPauseResume(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app *App, call func(string, string, any, int, any)) {
	t.Helper()
	const account, customer = "wk_takeover", "wm_customer_one"
	client, err := wechatkf.New(wechatkf.Config{
		CorpID: "ww_takeover", Secret: "fixture-secret", Token: "fixture-token",
		EncodingAESKey: base64.RawStdEncoding.EncodeToString(make([]byte, 32)), OpenKFIDs: []string{account},
	})
	if err != nil {
		t.Fatal(err)
	}
	app.SetWeChat(client, true, true)
	defer func() { app.wechat = nil }()
	firstAt := time.Now().UTC().Add(-time.Minute)
	addMessage := func(id, sender, text string, when time.Time) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := app.persistWeChatMessage(ctx, tx, account, wechatkf.Message{ID: id, OpenKFID: account,
			ExternalUserID: sender, Kind: "text", Text: text, Origin: wechatkf.OriginCustomer, SentAt: when}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	findLead := func(sender string) (string, int64) {
		t.Helper()
		var id string
		var event int64
		if err := pool.QueryRow(ctx, `SELECT lead_id,last_customer_event FROM office_wechat_threads WHERE account=$1 AND customer=$2`,
			account, sender).Scan(&id, &event); err != nil {
			t.Fatal(err)
		}
		return id, event
	}
	addMessage("request-before-takeover", customer, "周六上午有档期吗？", firstAt)
	mainID, _ := findLead(customer)
	const other = "wm_customer_two"
	const otherPrivate = "另一位客户的测试预约备注"
	addMessage("request-other-customer", other, otherPrivate, firstAt)
	otherID, _ := findLead(other)
	path, reply := "/api/owner/inbox/"+mainID, "/api/owner/leads/"+mainID+"/reply"
	var draft replyResponse
	call(http.MethodPost, reply, replyGenerateRequest{RequestKey: "wechat-takeover-initial"}, 200, &draft)
	initial := inboxSentRequest{RequestKey: "wechat-takeover-old-send", DraftID: draft.Draft.ID}
	call(http.MethodPost, reply+"/approve", replyReviewRequest{RequestKey: "wechat-takeover-initial-approve", DraftID: draft.Draft.ID}, 200, nil)
	call(http.MethodPost, "/api/owner/inbox/"+otherID+"/wechat/send", inboxSentRequest{RequestKey: "wechat-cross-thread-send", DraftID: initial.DraftID}, 409, nil)
	addMessage("changed-before-send", customer, "改问周日下午有档期吗？", firstAt.Add(time.Second))
	call(http.MethodPost, path+"/wechat/send", initial, 409, nil)
	call(http.MethodPut, path+"/wechat/pause", map[string]bool{"paused": true}, 200, nil)
	addMessage("refund-during-takeover", customer, "我要申请退款，请转人工。", firstAt.Add(2*time.Second))
	_, newest := findLead(customer)
	call(http.MethodPost, reply, replyGenerateRequest{RequestKey: "wechat-takeover-blocked"}, 409, nil)
	call(http.MethodPost, reply, replyGenerateRequest{RequestKey: "wechat-takeover-model-blocked", UseModel: true}, 409, nil)
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM office_reply_jobs WHERE lead_id=$1`, mainID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("paused conversation queued %d jobs: %v", queued, err)
	}
	call(http.MethodPut, path+"/wechat/pause", map[string]bool{"paused": false}, 200, nil)
	var pendingEvent int64
	if err := pool.QueryRow(ctx, `UPDATE office_reply_jobs SET ready_at=now() WHERE lead_id=$1 RETURNING event_id`, mainID).Scan(&pendingEvent); err != nil || pendingEvent != newest {
		t.Fatalf("resume requeued %d, want %d: %v", pendingEvent, newest, err)
	}
	if err := app.prepareInboxReply(ctx, inboxReplyJob{LeadID: mainID, EventID: newest}); err != nil {
		t.Fatal(err)
	}
	var detail inboxDetail
	call(http.MethodGet, path, nil, 200, &detail)
	if detail.Draft == nil || detail.Draft.Route != "handoff" || detail.Conversation.Priority != "urgent" || detail.WeChat.OwnerPaused {
		t.Fatalf("new refund was not available for manual review after resume: %+v", detail)
	}
	for _, message := range detail.Messages {
		if message.Text == otherPrivate {
			t.Fatal("a message from another customer appeared in this conversation")
		}
	}
	call(http.MethodPost, reply+"/approve", replyReviewRequest{RequestKey: "wechat-refund-approve", DraftID: detail.Draft.ID}, 409, nil)
}
