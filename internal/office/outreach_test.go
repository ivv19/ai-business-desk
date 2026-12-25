package office

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOutreachSourceKey(t *testing.T) {
	key, err := outreachSourceKey("https://EXAMPLE.test:443/requests?id=42&utm_source=share&igshid=tag#comments")
	if err != nil || key != "https://example.test/requests?id=42" {
		t.Fatalf("unexpected source key %q (%v)", key, err)
	}
	for _, source := range []string{"javascript:alert(1)", "/requests/42", "https://user@example.test/requests/42"} {
		if _, err := outreachSourceKey(source); err == nil {
			t.Errorf("unsupported source accepted: %s", source)
		}
	}
}

type outreachEvidenceCase struct {
	ID       string `json:"id"`
	Branch   string `json:"branch"`
	Eligible *bool  `json:"expected_eligible"`
	Public   struct {
		Invited bool `json:"explicit_invitation"`
		Allowed bool `json:"channel_allowed"`
		Fits    bool `json:"service_match"`
		Expired bool `json:"expired"`
	} `json:"public_input"`
	Followup struct {
		Trigger  string `json:"trigger"`
		Hours    int    `json:"elapsed_hours"`
		Replied  bool   `json:"customer_replied"`
		Declined bool   `json:"declined"`
		Sent     bool   `json:"previous_followup_sent"`
	} `json:"followup_input"`
}

func loadOutreachEvidence(t *testing.T, branch string) []outreachEvidenceCase {
	t.Helper()
	data, err := os.ReadFile("../../evals/outreach-evidence/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var evidence struct {
		Cases []outreachEvidenceCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &evidence); err != nil {
		t.Fatal(err)
	}
	var cases []outreachEvidenceCase
	for _, item := range evidence.Cases {
		if item.Branch == branch {
			if item.ID == "" || item.Eligible == nil {
				t.Fatalf("missing fixture ID or expectation: %+v", item)
			}
			cases = append(cases, item)
		}
	}
	if len(cases) == 0 {
		t.Fatalf("no evidence cases for %s", branch)
	}
	return cases
}

func TestPublicOutreachEvidence(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, followupLocation)
	for _, item := range loadOutreachEvidence(t, "public_source") {
		t.Run(item.ID, func(t *testing.T) {
			expiry := now.Add(time.Hour)
			if item.Public.Expired {
				expiry = now.Add(-time.Hour)
			}
			candidate := outreachItem{Invited: item.Public.Invited, ChannelAllows: item.Public.Allowed,
				ServiceFits: item.Public.Fits, ValidUntil: expiry}
			if blockers := candidate.blockers(now); (len(blockers) == 0) != *item.Eligible {
				t.Fatalf("expected eligible %t, reasons to block %v", *item.Eligible, blockers)
			}
		})
	}
}

func TestPostgresOutreachLifecycle(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	suffix, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_outreach_test_" + suffix}.Sanitize()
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
	const password = "isolated-test-outreach-owner"
	app, err := New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	var cookie *http.Cookie
	call := func(method, path string, body any, want int, result any) {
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
			t.Fatalf("%s %s returned %d, want %d. %s", method, path, res.Code, want, res.Body.String())
		}
		if path == "/api/login" {
			cookie = res.Result().Cookies()[0]
		}
		if result != nil {
			if err := json.Unmarshal(res.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	const root = "/api/owner/outreach"
	call(http.MethodGet, root, nil, http.StatusUnauthorized, nil)
	call(http.MethodPost, "/api/login", map[string]string{"password": password}, http.StatusOK, nil)
	now := time.Now().UTC()
	input := func(key string) outreachInput {
		return outreachInput{RequestKey: key, SourceURL: "https://example.test/requests/" + key,
			Demand: "寻找能在周末拍单人外景的摄影师", Service: "单人外景写真", Invited: true, ChannelAllows: true,
			ServiceFits: true, ValidUntil: now.Add(48 * time.Hour).Format(time.RFC3339)}
	}
	create := func(in outreachInput) outreachItem {
		t.Helper()
		var item outreachItem
		call(http.MethodPost, root, in, http.StatusCreated, &item)
		return item
	}
	action := func(item outreachItem, key, method, note string, rechecked bool, want int) outreachItem {
		t.Helper()
		var result outreachItem
		call(http.MethodPost, root+"/"+item.ID+"/actions", outreachAction{key, method, note, rechecked}, want, &result)
		return result
	}
	firstInput := input("first")
	firstInput.ChannelAllows = false
	firstInput.NextQuestion = "您计划在哪个城区拍摄？"
	first := create(firstInput)
	if len(first.Blockers) != 1 || first.Draft != "" {
		t.Fatalf("unchecked channel surfaced a draft: %+v", first)
	}
	action(first, "reserve", "reserve", "", true, http.StatusConflict)
	firstInput.ChannelAllows, firstInput.RequestKey = true, "reviewed"
	call(http.MethodPut, root+"/"+first.ID, firstInput, http.StatusOK, &first)
	duplicate := firstInput
	duplicate.RequestKey = "duplicate"
	duplicate.SourceURL += "?utm_source=share#thread"
	call(http.MethodPost, root, duplicate, http.StatusConflict, nil)
	action(first, "not-rechecked", "reserve", "", false, http.StatusConflict)
	ready := action(first, "reserve", "reserve", "", true, http.StatusOK)
	if ready.State != "ready" || !strings.Contains(ready.Draft, "周末") || !strings.Contains(ready.Draft, "单人外景写真") ||
		!strings.HasSuffix(ready.Draft, firstInput.NextQuestion) {
		t.Fatalf("eligible outreach did not carry the demand and service: %+v", ready)
	}
	if retry := action(first, "reserve", "reserve", "", true, http.StatusOK); retry.ID != ready.ID || retry.State != ready.State {
		t.Fatalf("request retry changed its result: %+v", retry)
	}
	action(first, "reserve-again", "reserve", "", true, http.StatusConflict)
	action(first, "early-reply", "replied", "想了解交付", false, http.StatusConflict)
	contacted := action(first, "contacted", "contacted", "在原帖问是否仍需要", false, http.StatusOK)
	if contacted.State != "contacted" || contacted.Draft != "" {
		t.Fatalf("sent draft was still available: %+v", contacted)
	}
	action(first, "second-contact", "contacted", "试图再次首联", false, http.StatusConflict)
	ack := action(first, "ack", "replied", "收到，谢谢。", false, http.StatusOK)
	if ack.FirstReplyAt == nil || ack.LeadID != "" || ack.AckNote == "" {
		t.Fatalf("plain acknowledgement counted as a business reply: %+v", ack)
	}
	action(first, "ack-again", "acknowledged", "看到了", false, http.StatusConflict)
	var result outreachResults
	call(http.MethodGet, root+"?stage=replied", nil, http.StatusOK, &result)
	if result.Totals != (outreachTotals{Contacted: 1, Replied: 1}) || len(result.Items) != 1 || result.Items[0].ID != first.ID {
		t.Fatalf("acknowledgement and reply filter mismatch: %+v", result)
	}
	replied := action(first, "reply", "replied", "想先问价格和成片数量", false, http.StatusOK)
	var lead Lead
	call(http.MethodGet, "/api/owner/leads/"+replied.LeadID, nil, http.StatusOK, &struct {
		Lead *Lead `json:"lead"`
	}{Lead: &lead})
	if replied.State != "replied" || lead.Scenario != "想先问价格和成片数量" || lead.OriginRef != firstInput.SourceURL ||
		replied.FirstReplyAt == nil || !replied.FirstReplyAt.Equal(*ack.FirstReplyAt) || replied.AckNote != ack.AckNote {
		t.Fatalf("actual reply did not become the corresponding consultation: %+v %+v", replied, lead)
	}
	action(first, "another-reply", "replied", "重复登记", false, http.StatusConflict)
	declined := create(input("decline"))
	action(declined, "decline", "declined", "对方希望停止联系", false, http.StatusOK)
	action(declined, "reserve", "reserve", "", true, http.StatusConflict)
	closed := create(input("closed"))
	action(closed, "closed", "closed", "需求已撤回", false, http.StatusOK)
	action(closed, "reserve", "reserve", "", true, http.StatusConflict)
	stale := input("expired")
	stale.ValidUntil = now.Add(-time.Hour).Format(time.RFC3339)
	expired := create(stale)
	action(expired, "reserve", "reserve", "", true, http.StatusConflict)
	for i := 0; i < 3; i++ {
		item := create(input(fmt.Sprintf("daily-%d", i)))
		want := http.StatusOK
		if i == 2 {
			want = http.StatusConflict
		}
		action(item, "reserve", "reserve", "", true, want)
	}
	rehearsalInput := firstInput
	rehearsalInput.IsTest, rehearsalInput.RequestKey = true, "rehearsal"
	rehearsal := create(rehearsalInput)
	action(rehearsal, "reserve", "reserve", "", true, http.StatusOK)
	action(rehearsal, "contacted", "contacted", "模拟原帖回应", false, http.StatusOK)
	testReply := action(rehearsal, "reply", "replied", "模拟客户继续问价", false, http.StatusOK)
	if err := pool.QueryRow(ctx, "SELECT is_test FROM office_leads WHERE id=$1", testReply.LeadID).Scan(&lead.IsTest); err != nil || !lead.IsTest {
		t.Fatalf("rehearsal was not kept out of production consultations: %v", err)
	}
	lateApproval := input("old-approval")
	lateApproval.IsTest = true
	late := create(lateApproval)
	action(late, "approved-yesterday", "reserve", "", true, http.StatusOK)
	if _, err := pool.Exec(ctx, "UPDATE office_outreach SET reserved_at=$2 WHERE id=$1", late.ID, now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	action(late, "late-send", "contacted", "超过核对有效期", false, http.StatusConflict)
	action(late, "reapprove", "reserve", "", true, http.StatusOK)
	action(late, "contacted", "contacted", "模拟原帖回应", false, http.StatusOK)
	stop := action(late, "stop-reply", "replied", "不用再联系我了。", false, http.StatusOK)
	if stop.State != "declined" || stop.LeadID != "" {
		t.Fatalf("opt-out must not become an intake lead: %+v", stop)
	}
	leadPath := "/api/owner/leads/" + replied.LeadID + "/actions"
	call(http.MethodPost, leadPath, actionInput{RequestKey: "outreach-qualify", Action: "qualify"}, http.StatusOK, nil)
	call(http.MethodPost, leadPath, actionInput{RequestKey: "outreach-book", Action: "schedule", ScheduledAt: now.Add(2 * time.Hour).Format(time.RFC3339)}, http.StatusOK, nil)
	call(http.MethodPost, leadPath, actionInput{RequestKey: "outreach-rebook", Action: "schedule", ScheduledAt: now.Add(4 * time.Hour).Format(time.RFC3339)}, http.StatusOK, nil)
	call(http.MethodPost, leadPath, actionInput{RequestKey: "outreach-cancel", Action: "cancel", Note: "客户改期"}, http.StatusOK, nil)
	call(http.MethodGet, root+"?stage=booked", nil, http.StatusOK, &result)
	if result.Totals != (outreachTotals{Contacted: 1, Replied: 1, Qualified: 1, Booked: 1}) ||
		len(result.Items) != 1 || result.Items[0].ID != first.ID || result.Items[0].AppointmentAt == nil {
		t.Fatalf("ever-booked should count once after reschedule and cancellation: %+v", result)
	}
	call(http.MethodGet, root+"?scope=test", nil, http.StatusOK, &result)
	if result.Totals != (outreachTotals{Contacted: 2, Replied: 2, Qualified: 1}) {
		t.Fatalf("test scope omitted or included real records: %+v", result)
	}
	if _, err := pool.Exec(ctx, `UPDATE office_outreach SET contacted_at=$2,first_reply_at=NULL WHERE id=$1`, first.ID, now.Add(-14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, root+"?stage=replied&period=7", nil, http.StatusOK, &result)
	if result.Totals != (outreachTotals{}) || len(result.Items) != 0 {
		t.Fatalf("old contact leaked into the recent period: %+v", result)
	}
	call(http.MethodGet, root+"?stage=replied&period=30", nil, http.StatusOK, &result)
	if result.Totals.Replied != 1 || len(result.Items) != 1 || result.Items[0].FirstReplyAt != nil {
		t.Fatalf("historical reply should count without inventing a date: %+v", result)
	}
	call(http.MethodGet, root+"?scope=bogus", nil, http.StatusBadRequest, nil)
	if _, err := pool.Exec(ctx, `UPDATE office_outreach SET reserved_at=$1 WHERE NOT is_test AND reserved_at IS NOT NULL`,
		now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		item := create(input(fmt.Sprintf("prior-week-%d", i)))
		if _, err := pool.Exec(ctx, `UPDATE office_outreach SET reserved_at=$2,state='ready' WHERE id=$1`,
			item.ID, now.Add(-48*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	weekly := create(input("weekly-limit"))
	action(weekly, "reserve", "reserve", "", true, http.StatusConflict)
}
