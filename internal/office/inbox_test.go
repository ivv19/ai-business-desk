package office

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/knowledge"
)

func TestPostgresInboxConversationRoundTrip(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	key, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_inbox_test_" + key}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := knowledge.New(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const password = "synthetic-test-inbox-owner"
	app, err := New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	var cookie *http.Cookie
	call := func(method, path string, input any, expected int, output any) {
		t.Helper()
		payload, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://example.test"+path, bytes.NewReader(payload))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s %s: status %d, wanted %d, body %s", method, path, res.Code, expected, res.Body)
		}
		if path == "/api/login" {
			cookie = res.Result().Cookies()[0]
		}
		if output != nil {
			if err := json.Unmarshal(res.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
	}
	const inboxPath = "/api/owner/inbox"
	call("GET", inboxPath, nil, 401, nil)
	call("GET", inboxPath+"/updates", nil, 401, nil)
	call("POST", "/api/login", map[string]string{"password": password}, 200, nil)

	create := func(key, contact string) Lead {
		t.Helper()
		var lead Lead
		call("POST", "/api/owner/leads", leadInput{RequestKey: key, Contact: contact, Scenario: "想看看外景写真样片", Source: "wechat", IsTest: true}, 201, &lead)
		return lead
	}
	primary := create("room-a", "林同学")
	other := create("room-b", "陶小姐")
	path := inboxPath + "/" + primary.ID
	leadPath := "/api/owner/leads/" + primary.ID
	var first inboxList
	call("GET", inboxPath+"?limit=1", nil, 200, &first)
	if len(first.Items) != 1 || first.Items[0].ID != other.ID || first.NextCursor == "" || !first.Items[0].Unread {
		t.Fatalf("first inbox page: %+v", first)
	}
	var next inboxList
	call("GET", inboxPath+"?limit=1&cursor="+first.NextCursor, nil, 200, &next)
	if len(next.Items) != 1 || next.Items[0].ID != primary.ID || next.NextCursor != "" {
		t.Fatalf("next inbox page: %+v", next)
	}
	var found inboxList
	call("GET", inboxPath+"?state=attention&q=林同学", nil, 200, &found)
	if len(found.Items) != 1 || found.Items[0].ID != primary.ID {
		t.Fatalf("query did not find only the matching customer: %+v", found)
	}

	get := func(query string) inboxDetail {
		t.Helper()
		var result inboxDetail
		call("GET", path+query, nil, 200, &result)
		return result
	}
	incomingOne := get("").Conversation.SeenThrough
	record := func(key, text string, occurredAt time.Time) followupEventResult {
		t.Helper()
		var out followupEventResult
		call("POST", leadPath+"/followup-events", followupEventInput{RequestKey: key, Kind: "customer_reply", Note: text, OccurredAt: occurredAt.Format(time.RFC3339Nano)}, 201, &out)
		return out
	}
	now := time.Now().UTC()
	recent := record("real-customer-reply", "想了解室内拍摄的方案。", now.Add(-time.Minute))
	call("PUT", path+"/seen", map[string]string{"through": incomingOne}, 200, nil)
	if c := get("").Conversation; !c.Unread || c.SeenThrough != strconv.FormatInt(recent.EventID, 10) {
		t.Fatalf("marking the previously loaded message hid a newer incoming message: %+v", c)
	}
	call("PUT", path+"/seen", map[string]string{"through": strconv.FormatInt(recent.EventID, 10)}, 200, nil)
	if c := get("").Conversation; c.Unread || c.Preview != "想了解室内拍摄的方案。" {
		t.Fatalf("new incoming message not reflected: %+v", c)
	}
	call("POST", leadPath+"/followup-events", followupEventInput{
		RequestKey: "return-old-quote", Kind: "quote_sent", Note: "此前通过微信发过旧报价。", OccurredAt: now.Add(-time.Hour).Format(time.RFC3339Nano),
	}, 201, nil)
	if c := get("").Conversation; c.Queue != "attention" || c.Reason != "new_message" {
		t.Fatalf("an older quote cannot answer a newer customer message: %+v", c)
	}

	var draft replyResponse
	call("POST", leadPath+"/reply", replyGenerateRequest{RequestKey: "draft-key"}, 200, &draft)
	if draft.Draft == nil || get("").Conversation.Reason != "pending_review" {
		t.Fatalf("reviewable draft missing: %+v", draft)
	}
	sentInput := inboxSentRequest{DraftID: draft.Draft.ID, RequestKey: "confirm-sent"}
	call("POST", path+"/sent", sentInput, 409, nil)
	for _, invalid := range []string{" \t\n", "内容\u0000", "A\u0001B", strings.Repeat("字", 683)} {
		call("POST", leadPath+"/reply/approve", replyReviewRequest{
			RequestKey: "reject-invalid-edit", DraftID: draft.Draft.ID, EditedReply: &invalid,
		}, 400, nil)
	}
	editedText := "  我可以先发两组室内拍摄样片给您。\r\n您想先看哪种风格？  "
	wantReply := "我可以先发两组室内拍摄样片给您。\n您想先看哪种风格？"
	approve := replyReviewRequest{RequestKey: "approve-draft", DraftID: draft.Draft.ID, EditedReply: &editedText}
	call("POST", "/api/owner/leads/"+other.ID+"/reply/approve", approve, 409, nil)
	call("POST", leadPath+"/reply/handoff", approve, 400, nil)
	call("PUT", path+"/pause", map[string]bool{"paused": true}, 200, nil)
	call("POST", leadPath+"/reply/approve", approve, 409, nil)
	call("PUT", path+"/pause", map[string]bool{"paused": false}, 200, nil)
	var approved replyResponse
	call("POST", leadPath+"/reply/approve", approve, 200, &approved)
	call("POST", leadPath+"/reply/approve", approve, 200, nil)
	differentText := "再改一版。"
	approve.EditedReply = &differentText
	call("POST", leadPath+"/reply/approve", approve, 409, nil)
	approve.RequestKey = "already-approved-edit"
	call("POST", leadPath+"/reply/approve", approve, 409, nil)
	call("GET", leadPath+"/reply", nil, 200, &approved)
	if approved.Draft == nil || approved.Draft.ID != draft.Draft.ID || !approved.Draft.Edited ||
		approved.Draft.Reply != wantReply || approved.Draft.OriginalReply != draft.Draft.Reply || !approved.Draft.BasisCurrent ||
		!slices.Contains(approved.Draft.Actions, "copy") || !slices.Equal(approved.Draft.References, draft.Draft.References) {
		t.Fatalf("edited approval did not preserve the basis and deliverable text: %+v", approved.Draft)
	}
	var recordedEdit, recordedOriginal string
	if err := pool.QueryRow(ctx, `SELECT payload->>'reply', payload->>'original_reply' FROM office_lead_events
		WHERE lead_id=$1 AND action='reply_approved' AND payload->>'edited'='true'`, primary.ID).Scan(&recordedEdit, &recordedOriginal); err != nil ||
		recordedEdit != wantReply || recordedOriginal != draft.Draft.Reply {
		t.Fatalf("approval event did not preserve both texts: %q %q (%v)", recordedEdit, recordedOriginal, err)
	}
	if c := get("").Conversation; c.Queue != "attention" || c.Reason != "approved_unsent" || c.Priority != "high" || c.PriorityReason != "approved_unsent" {
		t.Fatalf("approval was incorrectly counted as delivery: %+v", c)
	}
	call("PUT", path+"/pause", map[string]bool{"paused": true}, 200, nil)
	call("GET", leadPath+"/reply", nil, 200, &approved)
	if slices.Contains(approved.Draft.Actions, "copy") {
		t.Fatal("copy permission survived takeover")
	}
	call("PUT", path+"/pause", map[string]bool{"paused": false}, 200, nil)
	var sent, retry map[string]any
	call("POST", path+"/sent", sentInput, 200, &sent)
	call("GET", leadPath+"/reply", nil, 200, &approved)
	if slices.Contains(approved.Draft.Actions, "copy") {
		t.Fatal("copy permission survived recording delivery")
	}
	sentInput.RequestKey = "confirm-sent-retry"
	call("POST", path+"/sent", sentInput, 200, &retry)
	if sent["event_id"] != retry["event_id"] {
		t.Fatalf("duplicate sent record: first=%v retry=%v", sent, retry)
	}
	record("late-history", "这是更早问过的外景问题。", now.Add(-3*time.Minute))
	record("short-ack", "好的，谢谢！", now)
	detail := get("")
	if detail.Conversation.Reason != "operator_sent" || detail.Conversation.Queue != "handled" || detail.Conversation.Priority != "normal" {
		t.Fatalf("backfill or ack reopened a resolved thread: %+v", detail.Conversation)
	}
	if !slices.ContainsFunc(detail.Messages, func(m inboxMessage) bool {
		return m.Role == "operator" && m.Status == "sent_manually" && m.Text == wantReply
	}) {
		t.Fatalf("actual text of recorded manual delivery missing: %+v", detail.Messages)
	}
	page := get("?limit=2")
	if len(page.Messages) != 2 || page.NextCursor == "" || page.Messages[1].Status != "acknowledged" {
		t.Fatalf("latest message page: %+v", page)
	}
	older := get("?before=" + page.NextCursor + "&limit=2")
	if len(older.Messages) != 2 || older.Messages[1].ID == page.Messages[0].ID {
		t.Fatalf("earlier message page repeated the boundary: %+v", older)
	}
	var delta inboxUpdate
	call("GET", inboxPath+"/updates?after="+first.Version, nil, 200, &delta)
	if delta.Version == first.Version || delta.Reset || !slices.Equal(delta.ChangedIDs, []string{primary.ID}) {
		t.Fatalf("unexpected update revision and changed rooms: %+v", delta)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM office_inbox_threads WHERE lead_id=$1`, primary.ID); err != nil {
		t.Fatal(err)
	}
	if err := app.migrateInbox(ctx); err != nil {
		t.Fatal(err)
	}
	if restored := get(""); restored.Conversation.Reason != "operator_sent" || len(restored.Messages) != len(detail.Messages) {
		t.Fatalf("existing data not recovered by the inbox migration: %+v", restored)
	}
	record("refund-request", "我要申请退款，请找人工处理。", now)
	call("POST", "/api/owner/leads/"+other.ID+"/followup-events", followupEventInput{
		RequestKey: "refund-policy-question", Kind: "customer_reply", Note: "想了解你们的退款政策。", OccurredAt: now.Format(time.RFC3339Nano),
	}, 201, nil)
	var urgent inboxList
	call("GET", inboxPath+"?priority=urgent", nil, 200, &urgent)
	if len(urgent.Items) != 1 || urgent.Items[0].ID != primary.ID || urgent.Items[0].PriorityReason != "customer_dispute" {
		t.Fatalf("priority filter should include a dispute from the moment it arrives and exclude general policy questions: %+v", urgent)
	}
	var ranked inboxList
	call("GET", inboxPath+"?limit=1", nil, 200, &ranked)
	if len(ranked.Items) != 1 || ranked.Items[0].ID != primary.ID || ranked.NextCursor == "" {
		t.Fatalf("urgent item must lead the queue even with a more recent ordinary message: %+v", ranked)
	}
	call("GET", inboxPath+"?limit=1&cursor="+ranked.NextCursor, nil, 200, &next)
	if len(next.Items) != 1 || next.Items[0].ID != other.ID || next.NextCursor != "" {
		t.Fatalf("pagination must cross priority boundaries: %+v", next)
	}
	call("PUT", path+"/seen", map[string]string{"through": urgent.Items[0].SeenThrough}, 200, nil)
	call("GET", inboxPath+"?unread=true", nil, 200, &ranked)
	if len(ranked.Items) != 1 || ranked.Items[0].ID != other.ID || get("").Conversation.Priority != "urgent" {
		t.Fatalf("unread filter and marking seen must leave priority independent: %+v", ranked)
	}
	call("POST", leadPath+"/reply", replyGenerateRequest{RequestKey: "refund-draft"}, 200, &draft)
	if draft.Draft == nil || draft.Draft.Route != "handoff" {
		t.Fatalf("refund should create a handoff draft: %+v", draft)
	}
	refund := get("")
	if refund.Conversation.Queue != "attention" || refund.Conversation.Reason != "handoff" || refund.Conversation.Priority != "urgent" ||
		!slices.ContainsFunc(refund.Messages, func(m inboxMessage) bool { return m.Role == "agent" && m.Status == "handoff" }) {
		t.Fatalf("refund handoff should be explicit in the queue and timeline: %+v", refund)
	}
	booked := create("booked-takeover", "已预约客户")
	bookedPath := inboxPath + "/" + booked.ID
	bookedLeadPath := "/api/owner/leads/" + booked.ID
	call("POST", bookedLeadPath+"/actions", actionInput{RequestKey: "booked-qualify", Action: "qualify"}, 200, nil)
	call("POST", bookedLeadPath+"/actions", actionInput{RequestKey: "booked-schedule", Action: "schedule",
		ScheduledAt: now.Add(72 * time.Hour).Format(time.RFC3339)}, 200, nil)
	call("PUT", bookedPath+"/pause", map[string]bool{}, 400, nil)
	call("PUT", bookedPath+"/pause", map[string]bool{"paused": true}, 200, nil)
	call("PUT", bookedPath+"/pause", map[string]bool{"paused": true}, 200, nil)
	var bookedDetail inboxDetail
	call("GET", bookedPath, nil, 200, &bookedDetail)
	if !bookedDetail.Conversation.OwnerPaused || bookedDetail.Conversation.Status != "scheduled" || bookedDetail.Conversation.Reason != "handoff" || bookedDetail.Draft != nil {
		t.Fatalf("takeover should work before a draft without changing a confirmed appointment: %+v", bookedDetail)
	}
	var pausedEvents int
	for _, msg := range bookedDetail.Messages {
		if msg.Status == "inbox_paused" {
			pausedEvents++
		}
	}
	if pausedEvents != 1 {
		t.Fatalf("expected one takeover event after repeated PUT, found %d", pausedEvents)
	}
	var fresh followupEventResult
	call("POST", bookedLeadPath+"/followup-events", followupEventInput{
		RequestKey: "received-during-takeover", Kind: "customer_reply", Note: "照片是什么时候交付呢？",
	}, 201, &fresh)
	call("GET", bookedPath, nil, 200, &bookedDetail)
	if !bookedDetail.Conversation.OwnerPaused || bookedDetail.Conversation.Reason != "handoff" || bookedDetail.Draft != nil {
		t.Fatalf("a new inbound message must not override takeover: %+v", bookedDetail)
	}
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM office_reply_jobs WHERE lead_id=$1`, booked.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("no assistant job may be queued while the owner is handling the conversation: %d (%v)", queued, err)
	}
	call("POST", bookedLeadPath+"/reply", replyGenerateRequest{RequestKey: "blocked-local-draft"}, 409, nil)
	call("POST", bookedLeadPath+"/reply", replyGenerateRequest{RequestKey: "blocked-model-draft", UseModel: true}, 409, nil)
	call("PUT", bookedPath+"/pause", map[string]bool{"paused": false}, 200, nil)
	if _, err := pool.Exec(ctx, `UPDATE office_reply_jobs SET ready_at=now() WHERE lead_id=$1 AND event_id=$2`, booked.ID, fresh.EventID); err != nil {
		t.Fatal(err)
	}
	if err := app.prepareInboxReply(ctx, inboxReplyJob{LeadID: booked.ID, EventID: fresh.EventID}); err != nil {
		t.Fatal(err)
	}
	call("GET", bookedPath, nil, 200, &bookedDetail)
	if bookedDetail.Conversation.OwnerPaused || bookedDetail.Conversation.Status != "scheduled" || bookedDetail.Draft == nil || bookedDetail.Draft.InboundEventID != fresh.EventID {
		t.Fatalf("resuming should prepare a draft for the latest unhandled inbound and preserve the booking: %+v", bookedDetail)
	}
	t.Run("WeChat accepted receipt and human takeover", func(t *testing.T) {
		checkWeChatInboxOutcome(t, ctx, pool, app, call)
	})
	checkWeChatPauseResume(t, ctx, pool, app, call)
	checkCustomerReplyContinuity(t, call)
	checkEditedApprovalAfterPriceChange(t, ctx, pool, call)
}

func checkEditedApprovalAfterPriceChange(t *testing.T, ctx context.Context, pool *pgxpool.Pool, call func(string, string, any, int, any)) {
	t.Helper()
	version := func(id string, version int, amount int64) []knowledge.Fact {
		return []knowledge.Fact{{ID: id, Key: "edit-price-check", Kind: "package", Title: "单人棚拍加急套餐",
			PriceMinor: amount, Applicability: "工作日一人", Filename: "模拟价目.md", Line: 1, Version: version}}
	}
	_, err := pool.Exec(ctx, `INSERT INTO knowledge_documents
		(id,workspace,service,slug,filename,version,visibility,status,source_text,facts,issues,published_at)
		VALUES ('edit-price-v1',$1,$2,'edit-price','模拟价目.md',1,'public','published','',$3,'[]',now())`,
		knowledge.DefaultScope.Workspace, knowledge.DefaultScope.Service, version("edit-price-v1:package", 1, 59900))
	if err != nil {
		t.Fatal(err)
	}
	var lead Lead
	call(http.MethodPost, "/api/owner/leads", leadInput{RequestKey: "edit-price-lead", Contact: "合成价格测试", Scenario: "单人棚拍加急套餐怎么收费？", Source: "xiaohongshu", IsTest: true}, 201, &lead)
	replyPath := "/api/owner/leads/" + lead.ID + "/reply"
	var result replyResponse
	call(http.MethodPost, replyPath, replyGenerateRequest{RequestKey: "price-draft"}, 200, &result)
	if result.Draft == nil || len(result.Draft.References) != 1 || !strings.Contains(result.Draft.Reply, "599 元") {
		t.Fatalf("original draft did not cite the prior published price: %+v", result.Draft)
	}
	approvedText := "您问的加急套餐，工作日单人参考价是 599 元。我再帮您核对。"
	approve := replyReviewRequest{RequestKey: "price-edit-approve", DraftID: result.Draft.ID, EditedReply: &approvedText}
	call(http.MethodPost, replyPath+"/approve", approve, 200, &result)
	if result.Draft == nil || result.Draft.Reply != approvedText || !result.Draft.Edited || !result.Draft.BasisCurrent {
		t.Fatalf("approval did not return the edited text: %+v", result.Draft)
	}
	if _, err := pool.Exec(ctx, `UPDATE knowledge_documents SET version=2,facts=$1 WHERE id='edit-price-v1'`, version("edit-price-v1:package", 2, 69900)); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, replyPath, nil, 200, &result)
	if result.Draft == nil || result.Draft.BasisCurrent || result.Draft.Reply != approvedText || slices.Contains(result.Draft.Actions, "copy") {
		t.Fatalf("price update should preserve but invalidate the edited draft: %+v", result.Draft)
	}
	call(http.MethodPost, "/api/owner/inbox/"+lead.ID+"/sent", inboxSentRequest{RequestKey: "edit-price-blocked", DraftID: approve.DraftID}, 409, nil)
	result = replyResponse{}
	call(http.MethodPost, replyPath, replyGenerateRequest{RequestKey: "new-price-draft"}, 200, &result)
	if result.Draft == nil || result.Draft.ID == approve.DraftID || result.Draft.Edited || !strings.Contains(result.Draft.Reply, "699 元") {
		t.Fatalf("generation did not replace the stale draft with the new facts: %+v", result.Draft)
	}
}

func checkCustomerReplyContinuity(t *testing.T, call func(string, string, any, int, any)) {
	t.Helper()
	var lead Lead
	call(http.MethodPost, "/api/owner/leads", leadInput{RequestKey: "natural-initial", Contact: "合成客户", Scenario: "想咨询摄影", Source: "xiaohongshu", IsTest: true}, 201, &lead)
	leadPath := "/api/owner/leads/" + lead.ID
	replyPath := leadPath + "/reply"
	inboxPath := "/api/owner/inbox/" + lead.ID
	firstAt := time.Now().Add(-time.Minute)
	record := func(key, text string, after time.Duration) followupEventResult {
		t.Helper()
		var result followupEventResult
		call(http.MethodPost, leadPath+"/followup-events", followupEventInput{RequestKey: key, Kind: "customer_reply",
			Note: text, OccurredAt: firstAt.Add(after).Format(time.RFC3339Nano)}, 201, &result)
		return result
	}
	draftFor := func(key string) *replyDraft {
		t.Helper()
		var result replyResponse
		call(http.MethodPost, replyPath, replyGenerateRequest{RequestKey: key}, 200, &result)
		return result.Draft
	}
	first := record("natural-time", "12月19日下午两点半，先按我一个人问，有档没？", 0)
	draft := draftFor("natural-time-draft")
	if draft == nil || draft.Route != "confirm_slot" || draft.InboundEventID != first.EventID || !strings.Contains(draft.Reply, "12月19日下午两点半") {
		t.Fatalf("natural first question lost the supplied time: %+v", draft)
	}
	editedTimeReply := "我先帮您核对 12 月 19 日下午两点半。"
	call(http.MethodPost, replyPath+"/approve", replyReviewRequest{RequestKey: "approve-first-time", DraftID: draft.ID, EditedReply: &editedTimeReply}, 200, nil)
	latest := record("natural-time-changed", "日期还是19号哈。那三点呢？", time.Second)
	call(http.MethodPost, inboxPath+"/sent", inboxSentRequest{RequestKey: "prevent-stale-record", DraftID: draft.ID}, 409, nil)
	changed := draftFor("natural-time-second-draft")
	if changed == nil || changed.Route != "confirm_slot" || changed.InboundEventID != latest.EventID ||
		!strings.Contains(changed.Reply, "12月19日下午三点") || strings.Contains(changed.Reply, "两点半") {
		t.Fatalf("clarification did not keep the date and replace the hour: %+v", changed)
	}
	record("natural-delivery", "这个算活动跟拍，多久能拿到成片？", 2*time.Second)
	delivery := draftFor("natural-delivery-draft")
	if delivery == nil || delivery.Route != "handoff" || !strings.Contains(delivery.Reply, "成片") ||
		strings.Contains(delivery.Reply, "哪项服务") || strings.Contains(delivery.Reply, "12月19日") {
		t.Fatalf("delivery question received unrelated context: %+v", delivery)
	}
	stop := record("natural-stop", "算啦，朋友来不了，先别订也别再跟我发了。", 3*time.Second)
	if stop.Kind != "do_not_contact" {
		t.Fatalf("customer opt-out was not recorded: %+v", stop)
	}
	call(http.MethodPost, replyPath, replyGenerateRequest{RequestKey: "natural-after-stop"}, 409, nil)
	var detail inboxDetail
	call(http.MethodGet, inboxPath, nil, 200, &detail)
	if detail.Conversation.Reason != "do_not_contact" || detail.Draft == nil || detail.Draft.ID != delivery.ID {
		t.Fatalf("opt-out should stop new draft generation: %+v", detail)
	}
}
