package office

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresFollowupLifecycle(t *testing.T) {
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
	id, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_followup_test_" + id}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("cleanup test schema: %v", err)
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
	const password = "synthetic-test-followup-owner"
	app, err := New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	var cookie *http.Cookie
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, method, "http://example.test"+path, bytes.NewReader(data))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s want HTTP %d, got %d: %s", method, path, want, res.Code, res.Body)
		}
		if path == "/api/login" {
			cookie = res.Result().Cookies()[0]
		}
		return res.Body.Bytes()
	}
	call(http.MethodGet, "/api/owner/followups", nil, http.StatusUnauthorized)
	call(http.MethodPost, "/api/login", map[string]string{"password": password}, http.StatusOK)
	createLead := func(key string, isTest bool) Lead {
		t.Helper()
		var lead Lead
		response := call(http.MethodPost, "/api/owner/leads",
			leadInput{RequestKey: key, Contact: key, Scenario: "外景写真", IsTest: isTest}, http.StatusCreated)
		if err := json.Unmarshal(response, &lead); err != nil {
			t.Fatal(err)
		}
		return lead
	}
	now := time.Now().UTC().Truncate(time.Second)
	record := func(lead Lead, key, kind, note string, ago time.Duration, dueAt string) followupEventResult {
		t.Helper()
		var event followupEventResult
		data := call(http.MethodPost, "/api/owner/leads/"+lead.ID+"/followup-events", followupEventInput{
			RequestKey: key, Kind: kind, Note: note, OccurredAt: now.Add(-ago).Format(time.RFC3339), DueAt: dueAt,
		}, http.StatusCreated)
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		return event
	}
	list := func(data []byte) []followupItem {
		t.Helper()
		var response followupResponse
		if err := json.Unmarshal(data, &response); err != nil {
			t.Fatal(err)
		}
		return response.Items
	}
	scan := func(key string) []followupItem {
		t.Helper()
		return list(call(http.MethodPost, "/api/owner/followups/scan", replyRequest{RequestKey: key}, http.StatusOK))
	}

	callback := createLead("callback", false)
	dueAt := now.Add(-time.Hour).Format(time.RFC3339)
	evidence := record(callback, "callback", "callback_requested", "周五后请再联系我", 72*time.Hour, dueAt)
	quote := createLead("real-quote", false)
	record(quote, "quote", "quote_sent", "已在原渠道发出 699 元报价", 50*time.Hour, "")
	tooSoon := createLead("too-soon", false)
	record(tooSoon, "quote", "quote_sent", "刚报价", 2*time.Hour, "")
	old := createLead("old-quote", false)
	record(old, "quote", "quote_sent", "很早以前报过价", 15*24*time.Hour, "")
	testLead := createLead("test-quote", true)
	record(testLead, "quote", "quote_sent", "测试报价", 50*time.Hour, "")
	blocked := createLead("blocked", false)
	record(blocked, "quote", "quote_sent", "曾发报价", 50*time.Hour, "")
	record(blocked, "blocked", "do_not_contact", "客户要求停止联系", time.Hour, "")
	assigned := createLead("handoff", false)
	record(assigned, "quote", "quote_sent", "已报价", 72*time.Hour, "")
	call(http.MethodPost, "/api/owner/leads/"+assigned.ID+"/actions",
		actionInput{RequestKey: "handoff", Action: "handoff", Note: "本人接手"}, http.StatusOK)
	paused := createLead("paused-inbox", false)
	record(paused, "paused-quote", "quote_sent", "实际报价已发送", 50*time.Hour, "")
	call(http.MethodPut, "/api/owner/inbox/"+paused.ID+"/pause", map[string]bool{"paused": true}, http.StatusOK)
	requestedStop := createLead("stop-in-reply", false)
	record(requestedStop, "stop-quote", "quote_sent", "实际报价已发送", 50*time.Hour, "")
	if event := record(requestedStop, "manual-stop", "customer_reply", "请不要再联系我，谢谢。", time.Minute, ""); event.Kind != "do_not_contact" {
		t.Fatalf("explicit opt-out was not recorded: %+v", event)
	}
	booked := createLead("booked", false)
	record(booked, "quote", "quote_sent", "已报价", 72*time.Hour, "")
	call(http.MethodPost, "/api/owner/leads/"+booked.ID+"/actions",
		actionInput{RequestKey: "qualify", Action: "qualify"}, http.StatusOK)
	call(http.MethodPost, "/api/owner/leads/"+booked.ID+"/actions",
		actionInput{RequestKey: "schedule", Action: "schedule", ScheduledAt: now.Add(time.Hour).Format(time.RFC3339)}, http.StatusOK)
	pending := createLead("pending-reply", false)
	record(pending, "quote", "quote_sent", "再次咨询后仍有待审回复", 50*time.Hour, "")
	if _, err := pool.Exec(ctx, `INSERT INTO office_inquiry_replies(lead_id,lead_revision,body)
		SELECT id,updated_at,'{"status":"pending_review"}'::jsonb FROM office_leads WHERE id = $1`, pending.ID); err != nil {
		t.Fatal(err)
	}
	approvedDraft := createLead("approved-draft", false)
	if _, err := pool.Exec(ctx, "INSERT INTO office_lead_events(lead_id,action,note,created_at) VALUES ($1,'reply_approved','批准草稿但没有发送',$2)",
		approvedDraft.ID, now.Add(-72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	tasks := scan("first-scan")
	if len(tasks) != 2 || tasks[0].LeadID != callback.ID || tasks[0].Reason != "callback_due" ||
		tasks[0].EvidenceEventID != evidence.EventID || tasks[0].Evidence != "周五后请再联系我" ||
		tasks[1].LeadID != quote.ID || tasks[1].Reason != "quote_unanswered" {
		t.Fatalf("expected only callback then sent quote, got %+v", tasks)
	}
	if again := scan("repeat-scan"); !slices.Equal(tasks, again) {
		t.Fatalf("another scan duplicated or changed drafts: %+v", again)
	}
	draft := tasks[0]
	newReply := record(callback, "customer-reply", "customer_reply", "我改约下个月", time.Minute, "")
	if newReply.CancelledCount != 1 || newReply.LeadStatus != "needs_info" {
		t.Fatalf("expected cancellation and intake, got %+v", newReply)
	}
	if retry := record(callback, "customer-reply", "customer_reply", "我改约下个月", time.Minute, ""); retry != newReply {
		t.Fatalf("repeated event changed the receipt: %+v", retry)
	}
	call(http.MethodPost, "/api/owner/followups/"+draft.ID+"/mark-sent",
		followupResolveInput{RequestKey: "stale", Note: "模拟旧草稿的误操作"}, http.StatusConflict)
	call(http.MethodPost, "/api/owner/followups/"+tasks[1].ID+"/mark-sent",
		followupResolveInput{RequestKey: "confirm-manual", Note: "已从原渠道发出跟进"}, http.StatusOK)
	if tasks := scan("after-resolving"); len(tasks) != 0 {
		t.Fatalf("resolved drafts returned to queue: %+v", tasks)
	}
	capIDs := make(map[string]bool)
	for _, key := range []string{"cap-a", "cap-b", "cap-c", "cap-d", "cap-e", "cap-f"} {
		lead := createLead(key, false)
		capIDs[lead.ID] = true
		record(lead, "quote", "quote_sent", "手动报价记录", 50*time.Hour, "")
	}
	tasks = scan("limited")
	if len(tasks) != followupBatchSize {
		t.Fatalf("expected %d drafted candidates, got %d", followupBatchSize, len(tasks))
	}
	for i, item := range tasks {
		if !capIDs[item.LeadID] || i > 0 && tasks[i-1].LeadID >= item.LeadID {
			t.Fatalf("tied leads were not ordered deterministically: %+v", tasks)
		}
	}
	call(http.MethodPost, "/api/owner/followups/"+tasks[0].ID+"/dismiss",
		followupResolveInput{RequestKey: "dismiss", Note: "本人判断无需跟进"}, http.StatusOK)
	for _, item := range scan("remaining") {
		if item.LeadID == tasks[0].LeadID {
			t.Fatal("dismissed draft reappeared in this round")
		}
	}

	scheduled := createLead("scheduled-eligible", false)
	record(scheduled, "scheduled-quote", "quote_sent", "定时检查的报价记录", 50*time.Hour, "")
	const schedulePath = "/api/owner/followups/schedule"
	call(http.MethodPut, schedulePath, map[string]any{"enabled": true, "local_time": "10:15"}, http.StatusOK)
	if _, err := pool.Exec(ctx, `UPDATE office_followup_schedule SET next_run_at=$1 WHERE singleton`, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := app.runScheduledFollowups(ctx, now); err != nil {
		t.Fatal(err)
	}
	var state followupSchedule
	if err := json.Unmarshal(call(http.MethodGet, schedulePath, nil, http.StatusOK), &state); err != nil {
		t.Fatal(err)
	}
	if state.LastRun == nil || !state.LastRun.Equal(now) || state.Time != "10:15" ||
		state.NextRun == nil || !state.NextRun.Equal(nextFollowupRun(now, 10*60+15)) {
		t.Fatalf("invalid persisted schedule: %+v", state)
	}
	first := list(call(http.MethodGet, "/api/owner/followups", nil, http.StatusOK))
	if !slices.ContainsFunc(first, func(item followupItem) bool { return item.LeadID == scheduled.ID }) {
		t.Fatal("scheduled scan did not add the lead")
	}
	if err := app.runScheduledFollowups(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if repeat := list(call(http.MethodGet, "/api/owner/followups", nil, http.StatusOK)); !slices.Equal(repeat, first) {
		t.Fatal("scheduled scan repeated before next run")
	}

	const scanPath = "/api/owner/followups/scan"
	styled := createLead("styled-eligible", false)
	record(styled, "styled-quote", "quote_sent", "已发真实报价", 47*time.Hour+30*time.Minute, "")
	bad := followupScanInput{RequestKey: "styled-scan", Style: "other"}
	call(http.MethodPost, scanPath, bad, http.StatusBadRequest)
	styledInput := followupScanInput{RequestKey: "styled-scan", Style: "case_example"}
	withYoungLead := list(call(http.MethodPost, scanPath, styledInput, http.StatusOK))
	if !slices.Equal(withYoungLead, first) {
		t.Fatalf("style changed eligibility or previous drafts: %+v", withYoungLead)
	}
	record(styled, "styled-callback", "callback_requested", "一小时后再问我", 2*time.Hour, dueAt)
	styledInput.RequestKey = "styled-scan-ready"
	withStyled := list(call(http.MethodPost, scanPath, styledInput, http.StatusOK))
	var created *followupItem
	for i := range withStyled {
		if withStyled[i].LeadID == styled.ID {
			created = &withStyled[i]
			break
		}
	}
	if created == nil || !strings.Contains(created.Draft, "先确认有没有合适的案例") {
		t.Fatalf("styled draft not found in scan: %+v", withStyled)
	}
	for _, previous := range first {
		if !slices.Contains(withStyled, previous) {
			t.Fatalf("styled scan changed existing draft %+v", previous)
		}
	}
	var storedStyle string
	if err := pool.QueryRow(ctx, `SELECT payload->>'style' FROM office_lead_events
		WHERE action='followup_drafted' AND lead_id=$1`, styled.ID).Scan(&storedStyle); err != nil || storedStyle != "case_example" {
		t.Fatalf("stored draft style %q: %v", storedStyle, err)
	}
	styledInput.Style = "direct"
	call(http.MethodPost, scanPath, styledInput, http.StatusConflict)

	replays := loadOutreachEvidence(t, "existing_followup")
	for _, item := range replays {
		lead := createLead(item.ID, false)
		input := item.Followup
		elapsed := time.Duration(input.Hours) * time.Hour
		switch input.Trigger {
		case "quote_sent":
			record(lead, "public-case-quote", "quote_sent", "模拟已实发报价", elapsed, "")
		case "callback_requested":
			record(lead, "public-case-callback", "callback_requested", "模拟客户指定回访时间", 72*time.Hour,
				now.Add(-elapsed).Format(time.RFC3339))
		default:
			t.Fatalf("unknown evidence trigger: %s", input.Trigger)
		}
		if input.Replied {
			record(lead, "public-case-reply", "customer_reply", "客户继续咨询报价", time.Minute, "")
		}
		if input.Declined {
			record(lead, "public-case-decline", "do_not_contact", "客户明确拒绝联系", time.Minute, "")
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			candidates, err := findFollowupCandidates(ctx, tx, now, lead.ID, 1)
			if err != nil {
				return err
			}
			if input.Sent {
				if len(candidates) != 1 {
					t.Fatalf("%s: fixture must qualify before simulating first followup", item.ID)
				}
				if err := createFollowupDraft(ctx, tx, candidates[0], now, ""); err != nil {
					return err
				}
				var draftID string
				if err := tx.QueryRow(ctx, "SELECT id FROM office_followup_drafts WHERE lead_id=$1", lead.ID).Scan(&draftID); err != nil {
					return err
				}
				if err := resolveFollowup(ctx, tx, draftID, "sent_manually", "模拟针对同一报价跟进过一次"); err != nil {
					return err
				}
				candidates, err = findFollowupCandidates(ctx, tx, now, lead.ID, 1)
				if err != nil {
					return err
				}
			}
			if (len(candidates) > 0) != *item.Eligible {
				t.Fatalf("%s: expected eligible %t, got %+v", item.ID, *item.Eligible, candidates)
			}
			return nil
		}); err != nil {
			t.Fatalf("%s: %v", item.ID, err)
		}
	}
	t.Logf("verified %d publicly sourced follow-up replays", len(replays))
}

func TestFollowupWordingPreservesEvidenceAndVariesStyle(t *testing.T) {
	for _, rule := range []struct {
		reason string
		marker string
	}{
		{"callback_due", "约好"},
		{"quote_unanswered", "报价"},
	} {
		for _, variant := range []struct {
			style  string
			marker string
		}{
			{"consultative", "需求或顾虑"},
			{"case_example", "先确认有没有合适的案例"},
			{"direct", "方便的时间"},
		} {
			draft := followupWording(rule.reason, variant.style)
			if !strings.Contains(draft, rule.marker) || !strings.Contains(draft, variant.marker) ||
				draft == followupWording(rule.reason, "") {
				t.Fatalf("%s/%s unexpected draft %q", rule.reason, variant.style, draft)
			}
		}
	}
}

func TestNextFollowupRunSkipsWeekend(t *testing.T) {
	fridayAfterRun := time.Date(2026, 12, 4, 11, 0, 0, 0, followupLocation)
	want := time.Date(2026, 12, 7, 10, 15, 0, 0, followupLocation)
	if got := nextFollowupRun(fridayAfterRun, 10*60+15); !got.Equal(want) {
		t.Fatalf("next weekday = %s, want %s", got, want)
	}
}
