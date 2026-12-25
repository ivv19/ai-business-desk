package office

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xuri/excelize/v2"
)

func TestCustomerInsightEvidence(t *testing.T) {
	createdAt := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deliveredAt := createdAt.Add(time.Hour)
	beforeDelivery := createdAt.Add(time.Minute)
	afterDelivery := deliveredAt.Add(time.Minute)
	inbound := func(id int64, text string, at *time.Time) customerEvidence {
		return customerEvidence{Text: text, Source: "customer_message", EventID: id, OccurredAt: at}
	}
	assertIntent := func(text, expected string, rebooking bool) {
		t.Helper()
		if state, _ := customerBookingSignal(text, rebooking); state != expected {
			t.Errorf("intent for %q (rebooking=%v) = %s; want %s", text, rebooking, state, expected)
		}
	}
	assertIntent("只是查下星期天的档期", "unknown", false)
	assertIntent("以前想预约，现在先不预约了", "declined", false)
	assertIntent("原先不想预约但是现在想约周六", "requested", false)
	assertIntent("我还不确定要不要预约", "undecided", false)
	assertIntent("这个规则是怎么取消预约的", "unknown", false)
	assertIntent("后来看情况，不一定会再预约", "unknown", true)
	assertIntent("之前说我想再预约", "unknown", true)
	assertIntent("暂时不想再预约", "declined", true)
	assertIntent("下次想再约", "requested", true)

	insights := inferCustomerInsights("想预约，喜欢自然光", createdAt, &deliveredAt, []customerEvidence{
		inbound(4, "下次想再约，微信联系就好，号码是13800000000", &afterDelivery),
		inbound(3, "以后不会再约", &beforeDelivery),
	}, nil)
	if insights.BookingIntent != "requested" || insights.BookingIntentEvidence == nil || insights.BookingIntentEvidence.Source != "inquiry" ||
		insights.RebookingIntent != "requested" || insights.RebookingIntentEvidence == nil || insights.RebookingIntentEvidence.EventID != 4 ||
		insights.CommunicationPreference != "微信沟通" || len(insights.Preferences) != 1 || len(insights.PreferenceEvidence) != 1 {
		t.Fatalf("unexpected insight sources: %+v", insights)
	}
	insights = inferCustomerInsights("", createdAt, &deliveredAt, []customerEvidence{
		inbound(5, "我不确定要不要再预约", &afterDelivery),
		inbound(4, "下次想再约", &afterDelivery),
	}, nil)
	if insights.RebookingIntent != "unknown" || insights.RebookingIntentEvidence != nil {
		t.Fatalf("a new uncertainty left a false rebooking signal: %+v", insights)
	}
	insights = inferCustomerInsights("", createdAt, &deliveredAt, []customerEvidence{
		inbound(4, "下次想再约", &beforeDelivery),
	}, nil)
	if insights.RebookingIntent != "unknown" {
		t.Fatalf("annotated rebooking before delivery: %+v", insights)
	}
	insights = inferCustomerInsights("想预约", createdAt, nil, []customerEvidence{
		inbound(5, "不要给我打电话", &afterDelivery),
	}, nil)
	if insights.CommunicationPreference != "不便电话或语音" || insights.BookingIntent != "requested" {
		t.Fatalf("a channel preference incorrectly stopped all contact: %+v", insights)
	}
	insights = inferCustomerInsights("想预约", createdAt, &deliveredAt, []customerEvidence{
		inbound(8, "下次想再约", &afterDelivery),
		inbound(7, "算啦，别再跟我发了", &afterDelivery),
	}, nil)
	if insights.CommunicationPreference != "停止联系" || insights.BookingIntent != "declined" || insights.RebookingIntent != "unknown" ||
		insights.BookingIntentEvidence == nil || insights.BookingIntentEvidence.EventID != 7 {
		t.Fatalf("a refusal did not override booking: %+v", insights)
	}
}

func TestCustomerWorkbook(t *testing.T) {
	appointment := time.Date(2026, 12, 10, 1, 30, 0, 0, time.UTC)
	book, err := customerWorkbook(func(add func(customerRecord) error) error {
		return add(customerRecord{
			ID: "fixture", Contact: "0013800000000", Priority: "urgent", Status: "scheduled",
			Scenario: `=HYPERLINK("https://example.com","fixture")`, AppointmentStatus: "scheduled",
			ScheduledAt: &appointment, UpdatedAt: appointment,
			customerInsights: customerInsights{
				BookingIntent: customerIntentRequested, BookingIntentEvidence: &customerEvidence{Text: "我想预约下周六"},
				Preferences: []string{"喜欢自然光"}, PreferenceEvidence: []customerEvidence{{Text: "喜欢自然光"}},
				CommunicationPreference: "文字沟通", CommunicationPreferenceEvidence: &customerEvidence{Text: "文字沟通就好"},
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	var data bytes.Buffer
	if err := book.Write(&data); err != nil {
		t.Fatal(err)
	}
	reopened, err := excelize.OpenReader(&data)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for cell, expected := range map[string]string{
		"A1": "客户称呼或联系方式", "A2": "0013800000000", "C2": "已预约", "D2": "紧急",
		"G2": `=HYPERLINK("https://example.com","fixture")`, "K2": "2026-12-10 09:30", "N2": "fixture",
		"O2": "明确想约", "P2": "我想预约下周六", "Q2": "喜欢自然光", "S2": "文字沟通", "U2": "暂无依据",
	} {
		value, err := reopened.GetCellValue(customerSheetName, cell)
		if err != nil || value != expected {
			t.Fatalf("%s = %q (%v); want %q", cell, value, err, expected)
		}
	}
	formula, err := reopened.GetCellFormula(customerSheetName, "G2")
	if err != nil || formula != "" {
		t.Fatalf("customer text must remain literal: %q (%v)", formula, err)
	}
	panes, err := reopened.GetPanes(customerSheetName)
	if err != nil || !panes.Freeze || panes.TopLeftCell != "B2" {
		t.Fatalf("unexpected frozen rows and columns: %+v (%v)", panes, err)
	}
	tables, err := reopened.GetTables(customerSheetName)
	if err != nil || len(tables) != 1 || tables[0].Range != "A1:V2" {
		t.Fatalf("unexpected Excel table: %+v (%v)", tables, err)
	}
}

func TestPostgresCustomerDirectory(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	random, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_customers_" + random}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean up customer test schema: %v", err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const password = "synthetic-customer-directory-test"
	app, err := New(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
		INSERT INTO office_leads (id,contact,scenario,goal,preferred_time,source,content_id,origin_ref,status,updated_at)
		VALUES
			('a','小郭','客户情况','','','wechat','','','qualified','2026-12-01T12:00:00Z'),
			('b','阿周','客户情况','','','douyin','','','qualified','2026-12-02T12:00:00Z'),
			('c','小欧','客户情况','','','wechat','','','scheduled','2026-12-03T12:00:00Z');
		SELECT office_inbox_refresh('a');
		UPDATE office_inbox_threads SET priority=2,priority_reason='customer_dispute' WHERE lead_id='a';`)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	app.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	call := func(method, path, body string, want int) ([]byte, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s returned HTTP %d (%v), want %d: %s", method, path, resp.StatusCode, err, want, data)
		}
		return data, resp.Header
	}
	call(http.MethodGet, "/api/owner/customers", "", http.StatusUnauthorized)
	call(http.MethodGet, "/api/owner/customers.xlsx", "", http.StatusUnauthorized)
	call(http.MethodPost, "/api/login", `{"password":"`+password+`"}`, http.StatusOK)
	call(http.MethodGet, "/api/owner/customers?priority=unknown", "", http.StatusBadRequest)
	call(http.MethodGet, "/api/owner/customers?appointment=unknown", "", http.StatusBadRequest)
	call(http.MethodGet, "/api/owner/customers?booking_intent=confirmed", "", http.StatusBadRequest)
	call(http.MethodGet, "/api/owner/customers?scope=unknown", "", http.StatusBadRequest)

	const viewsPath = "/api/owner/customer-views"
	const viewBody = `{"request_key":"save-urgent-1","name":"微信需要先处理","filters":{"status":"qualified","source":"wechat","priority":"urgent"}}`
	data, _ := call(http.MethodPost, viewsPath, viewBody, http.StatusCreated)
	var view customerView
	if err := json.Unmarshal(data, &view); err != nil || view.ID == "" || view.Filters.Priority != "urgent" {
		t.Fatalf("saved view = %+v (%v)", view, err)
	}
	replayed, _ := call(http.MethodPost, viewsPath, viewBody, http.StatusCreated)
	if !bytes.Equal(data, replayed) {
		t.Fatal("repeating save with the same request key created a changed response")
	}
	call(http.MethodPost, viewsPath, strings.Replace(viewBody, "save-urgent-1", "save-urgent-2", 1), http.StatusConflict)
	list := func(query string, wantTotal int, wantIDs string) {
		t.Helper()
		data, _ := call(http.MethodGet, "/api/owner/customers?"+query, "", http.StatusOK)
		var result struct {
			Total int              `json:"total"`
			Items []customerRecord `json:"items"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		var ids strings.Builder
		for _, item := range result.Items {
			ids.WriteString(item.ID)
		}
		if result.Total != wantTotal || ids.String() != wantIDs {
			t.Fatalf("query %q returned %+v, expected %d and %q", query, result, wantTotal, wantIDs)
		}
	}
	list("limit=1&offset=1", 3, "b")
	list("view_id="+view.ID, 1, "a")
	list("view_id="+view.ID+"&priority=normal", 0, "")
	data, headers := call(http.MethodGet, "/api/owner/customers.xlsx?view_id="+view.ID+"&limit=1&offset=1", "", http.StatusOK)
	if !strings.HasPrefix(headers.Get("Content-Disposition"), "attachment;") || headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected Excel response headers: %v", headers)
	}
	book, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	rows, err := book.GetRows(customerSheetName)
	if err != nil || len(rows) != 2 || rows[1][0] != "小郭" || rows[1][3] != "紧急" {
		t.Fatalf("view export rows = %+v (%v)", rows, err)
	}
	if _, err := db.Exec(ctx, `UPDATE office_leads SET status='completed' WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	list("view_id="+view.ID, 0, "")
	call(http.MethodDelete, viewsPath+"/"+view.ID, "", http.StatusOK)
	call(http.MethodGet, "/api/owner/customers?view_id="+view.ID, "", http.StatusNotFound)

	if _, err := db.Exec(ctx, `
		UPDATE office_leads SET scenario='想预约周五，喜欢自然光',appointment_status='completed',is_test=true WHERE id='a';
		UPDATE office_leads SET scenario='想预约周四' WHERE id='b';
		UPDATE office_leads SET scenario='想预约周日',appointment_status='scheduled' WHERE id='c';
		INSERT INTO office_lead_events (lead_id,action,note,created_at)
		VALUES ('a','complete','已交付','2026-12-04T12:00:00Z'),('c','followup_quote_sent','客户会再约','2026-12-05T12:00:00Z');
		WITH events AS (
			INSERT INTO office_lead_events (lead_id,action,note,created_at) VALUES
			('a','followup_customer_reply','下次想再约','2026-12-03T12:00:00Z'),
			('a','followup_customer_reply','暂时不想再预约','2026-12-05T12:00:00Z'),
			('b','followup_customer_reply','不用预约了','2026-12-05T12:00:00Z'),
			('c','followup_customer_reply','微信联系就行','2026-12-05T12:00:00Z')
			RETURNING id,lead_id,created_at
		)
		INSERT INTO office_followup_signals (event_id,lead_id,kind,occurred_at) SELECT id,lead_id,'customer_reply',created_at FROM events;`); err != nil {
		t.Fatal(err)
	}
	list("booking_intent=requested&limit=1&offset=1", 2, "a")
	list("appointment=scheduled&booking_intent=requested&rebooking_intent=unknown", 1, "c")
	list("booking_intent=declined", 1, "b")
	list("rebooking_intent=declined", 1, "a")
	list("scope=all", 3, "cba")
	list("scope=test", 1, "a")
	list("scope=live", 2, "cb")

	data, _ = call(http.MethodPost, viewsPath, `{"name":"已交付拒绝再约","request_key":"save-rebooking-1","filters":{"appointment":"completed","rebooking_intent":"declined","booking_intent":"requested","scope":"test"}}`, http.StatusCreated)
	if err := json.Unmarshal(data, &view); err != nil || view.Filters.RebookingIntent != "declined" || view.Filters.Appointment != "completed" || view.Filters.Scope != "test" {
		t.Fatalf("saved intent view = %+v (%v)", view, err)
	}
	list("view_id="+view.ID, 1, "a")
	list("view_id="+view.ID+"&booking_intent=declined", 0, "")
	list("view_id="+view.ID+"&scope=live", 0, "")
	data, _ = call(http.MethodGet, "/api/owner/customers.xlsx?view_id="+view.ID, "", http.StatusOK)
	filteredBook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer filteredBook.Close()
	rows, err = filteredBook.GetRows(customerSheetName)
	if err != nil || len(rows) != 2 || len(rows[1]) != 22 || rows[1][0] != "小郭" || rows[1][12] != "是" ||
		rows[1][20] != "明确暂不约" || rows[1][21] != "暂时不想再预约" {
		t.Fatalf("intent export rows = %+v (%v)", rows, err)
	}
	data, _ = call(http.MethodGet, "/api/owner/customers?appointment=scheduled", "", http.StatusOK)
	var displayed struct {
		Items []customerRecord `json:"items"`
	}
	if err := json.Unmarshal(data, &displayed); err != nil || len(displayed.Items) != 1 {
		t.Fatalf("customer insights payload = %s (%v)", data, err)
	}
	item := displayed.Items[0]
	if item.CommunicationPreference != "微信沟通" || item.CommunicationPreferenceEvidence == nil ||
		item.CommunicationPreferenceEvidence.Source != "customer_message" || item.CommunicationPreferenceEvidence.EventID == 0 ||
		item.RebookingIntent != "unknown" || item.RebookingIntentEvidence != nil {
		t.Fatalf("customer message evidence failed: %+v", item.customerInsights)
	}
}
