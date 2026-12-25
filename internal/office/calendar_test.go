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
	"pet-grooming-agent/internal/knowledge"
)

func TestExactCalendarRequest(t *testing.T) {
	for input, expected := range map[string]string{
		"请问 2031年7月7日下午3点半有档期吗？":     "2031-07-07T15:30:00+08:00",
		"你好，2031-07-07 15:30 可以吗？":   "2031-07-07T15:30:00+08:00",
		"2031-07-07 15:30":           "2031-07-07T15:30:00+08:00",
		"2031-07-07 15:30以后":         "",
		"2031年7月7日3点有档期吗？":           "",
		"2031-07-07T15:30:00-05:00":  "",
		"2031-07-07 15:30或18:30可以吗？": "",
		"我不想约2031-07-07 15:30":       "",
		"2031-02-30 15:30 可以吗？":      "",
		"2031年7月7日晚上8点80分可以吗？":       "",
		"2031年7月7日上午15点可以吗？":         "",
		"明天下午3点有空吗？":                 "",
	} {
		got, ok := requestedCalendarStart(input)
		if ok != (expected != "") || (ok && got.Format(time.RFC3339) != expected) {
			t.Errorf("requestedCalendarStart(%q) = %v, %v, want %q", input, got, ok, expected)
		}
	}
}

func TestCalendarInContextStillRequiresOneUnambiguousLocalTime(t *testing.T) {
	for _, input := range []string{
		"您好，我想拍外景照，想约 2031年7月7日下午3点拍摄，还有空吗？",
		"我们两个人拍摄，2031-07-07 15:00有档期吗？",
	} {
		start, ok := contextualCalendarStart(input)
		if !ok || start.Format(time.RFC3339) != "2031-07-07T15:00:00+08:00" {
			t.Errorf("contextualCalendarStart(%q) = %v, %t", input, start, ok)
		}
	}
	for _, input := range []string{
		"想约2031-07-07 15:00或16:30拍摄，有档期吗？",
		"想约2031-07-07T15:00:00-05:00拍摄，有档期吗？",
		"想约2031-07-07 15:00（当地时间）拍摄，有档期吗？",
		"明天下午3点拍摄，还有空吗？",
		"2031-07-07 15:00之前能交付吗？",
	} {
		if start, ok := contextualCalendarStart(input); ok {
			t.Errorf("contextualCalendarStart(%q) guessed %s", input, start.Format(time.RFC3339))
		}
	}
}

func TestPostgresCalendarAppointmentsAndReplyEvidence(t *testing.T) {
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
	schema := pgx.Identifier{"office_calendar_test_" + id}.Sanitize()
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
	const password = "local-calendar-integration-owner"
	app, err := New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	var cookie *http.Cookie
	call := func(method, path string, input any, expected int, output any) string {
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
		return res.Body.String()
	}
	const calendarPath = "/api/owner/calendar"
	const eventsPath = calendarPath + "/events"
	const day = calendarPath + "?from=2031-07-07&to=2031-07-08"
	call("GET", day, nil, 401, nil)
	call("POST", "/api/login", map[string]string{"password": password}, 200, nil)
	call("GET", calendarPath+"?from=2031-06-01&to=2031-09-01", nil, 400, nil)
	call("GET", calendarPath+"?from=2031-07-07&to=2031-07-07", nil, 400, nil)
	var calendar calendarResult
	call("GET", day, nil, 200, &calendar)
	if calendar.Events == nil || len(calendar.Events) != 0 || calendar.Timezone != "Asia/Shanghai" {
		t.Fatalf("expected empty calendar and Beijing timing: %+v", calendar)
	}
	parse := func(value string) time.Time {
		t.Helper()
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	private := calendarEventInput{RequestKey: "manual", Title: "内部私事", Notes: "私有信息不得进入回复",
		StartAt: parse("2031-07-07T07:00:00Z"), EndAt: parse("2031-07-07T07:30:00Z"), BlocksTime: true}
	var created, replayed calendarEventResult
	call("POST", eventsPath, private, 201, &created)
	call("POST", eventsPath, private, 201, &replayed)
	if created.Event.ID == "" || created.Event.ID != replayed.Event.ID || created.Event.Revision != 1 ||
		created.Event.StartAt.Format(time.RFC3339) != "2031-07-07T15:00:00+08:00" {
		t.Fatalf("calendar event retry or timezone differs: %+v, %+v", created, replayed)
	}
	allDay := calendarEventInput{RequestKey: "all-day", Title: "可并行的准备工作", AllDay: true,
		StartAt: parse("2031-07-06T00:00:00+08:00"), EndAt: parse("2031-07-08T00:00:00+08:00")}
	call("POST", eventsPath, allDay, 201, nil)
	call("GET", day, nil, 200, &calendar)
	if len(calendar.Events) != 2 || !calendar.Events[0].AllDay || calendar.Events[1].ID != created.Event.ID {
		t.Fatalf("calendar did not include all-day overlap: %+v", calendar.Events)
	}
	call("GET", calendarPath+"?from=2031-07-08&to=2031-07-09", nil, 200, &calendar)
	if len(calendar.Events) != 0 {
		t.Fatalf("calendar included an event whose exclusive end has passed: %+v", calendar.Events)
	}

	call("PUT", "/api/owner/service", serviceInput{Title: "外景拍摄", Summary: "拍照咨询", Audience: "有外景需求的客户",
		Deliverable: "数码照片", Price: "面议", Duration: 30}, 200, nil)
	call("POST", "/api/owner/service/publish", nil, 200, nil)
	ownerCookie := cookie
	cookie = nil
	var lead, stopped Lead
	call("POST", "/api/leads", leadInput{RequestKey: "customer", Contact: "乔同学", Scenario: "外景拍摄", Source: "website"}, 201, &lead)
	call("POST", "/api/leads", leadInput{RequestKey: "customer-stopped", Contact: "合成停联客户",
		Scenario: "算啦，朋友来不了，先别订也别再跟我发了。", Source: "website"}, 201, &stopped)
	cookie = ownerCookie
	var detail inboxDetail
	call("GET", "/api/owner/inbox/"+stopped.ID, nil, 200, &detail)
	if detail.Conversation.Reason != "do_not_contact" || detail.Draft != nil {
		t.Fatalf("public opt-out did not stop replies: %+v", detail)
	}
	leadPath := "/api/owner/leads/" + lead.ID
	call("POST", leadPath+"/followup-events", followupEventInput{RequestKey: "request-time", Kind: "customer_reply",
		Note: "您好，我想拍外景照，想约 2031年7月7日下午3点拍摄，还有空吗？", OccurredAt: time.Now().UTC().Format(time.RFC3339Nano)}, 201, nil)
	call("POST", leadPath+"/actions", actionInput{RequestKey: "qualify", Action: "qualify"}, 200, nil)
	schedule := actionInput{RequestKey: "appointment-at-three", Action: "schedule", ScheduledAt: "2031-07-07T15:00:00+08:00"}
	if body := call("POST", leadPath+"/actions", schedule, 409, nil); !strings.Contains(body, "slot_unavailable") {
		t.Fatalf("expected booking collision: %s", body)
	}
	var reply replyResponse
	call("POST", leadPath+"/reply", replyGenerateRequest{RequestKey: "blocked-draft"}, 200, &reply)
	if reply.Draft == nil || reply.Draft.Route != "confirm_slot" || !strings.Contains(reply.Draft.Reply, "与当前日程有冲突") ||
		strings.Contains(reply.Draft.Reply, private.Title) || strings.Contains(reply.Draft.Reply, private.Notes) ||
		!slices.ContainsFunc(reply.Draft.References, func(reference replyReference) bool { return reference.Kind == "calendar" }) {
		t.Fatalf("draft missed anonymous calendar evidence or changed approval route: %+v", reply.Draft)
	}
	manualPath := eventsPath + "/" + created.Event.ID
	private.RequestKey, private.Revision, private.BlocksTime = "change", 1, false
	var changed calendarEventResult
	call("PUT", manualPath, private, 200, &changed)
	if changed.Event.Revision != 2 || changed.Event.BlocksTime {
		t.Fatalf("manual event revision or blocking flag invalid: %+v", changed)
	}
	private.RequestKey = "stale-update"
	call("PUT", manualPath, private, 409, nil)
	call("GET", leadPath+"/reply", nil, 200, &reply)
	if reply.Draft == nil || reply.Draft.BasisCurrent {
		t.Fatalf("draft remained actionable after calendar evidence changed: %+v", reply.Draft)
	}
	call("POST", leadPath+"/reply", replyGenerateRequest{RequestKey: "free-draft"}, 200, &reply)
	if reply.Draft == nil || reply.Draft.Route != "confirm_slot" || strings.Contains(reply.Draft.Reply, "与当前日程有冲突") ||
		strings.Contains(reply.Draft.Reply, "已确认至") {
		t.Fatalf("draft treated lack of a blocked slot as confirmed: %+v", reply.Draft)
	}
	call("POST", leadPath+"/actions", schedule, 200, nil)
	private.RequestKey, private.Revision, private.BlocksTime = "reblock", 2, true
	call("PUT", manualPath, private, 409, nil)
	call("GET", day, nil, 200, &calendar)
	appointment := slices.IndexFunc(calendar.Events, func(event calendarEvent) bool { return event.Kind == "appointment" })
	if len(calendar.Events) != 3 || appointment < 0 || calendar.Events[appointment].LeadID != lead.ID ||
		calendar.Events[appointment].Status != "scheduled" || calendar.Events[appointment].EndAt.Format(time.RFC3339) != "2031-07-07T15:30:00+08:00" {
		t.Fatalf("confirmed appointment absent from calendar: %+v", calendar.Events)
	}
	call("DELETE", eventsPath+"/"+calendar.Events[appointment].ID,
		map[string]any{"request_key": "reject-appointment-delete", "revision": 1}, 404, nil)
	call("DELETE", manualPath, map[string]any{"request_key": "manual-delete", "revision": 2}, 200, nil)
	call("GET", day, nil, 200, &calendar)
	if len(calendar.Events) != 2 {
		t.Fatalf("manually deleted event still present: %+v", calendar.Events)
	}
}
