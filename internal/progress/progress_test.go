package progress

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pet-grooming-agent/internal/office"
)

func TestSupportedQuestions(t *testing.T) {
	for _, tc := range []struct {
		text string
		want query
	}{
		{"请问，这条咨询做到哪一步了？", leadProgress},
		{"下一步是什么", leadProgress},
		{"哪些在等人工？", handoffs},
		{"哪些线索在等人工", handoffs},
		{"哪些需要我处理？", ownerAttention},
		{"帮我看看今天有多少预约？", todayAppointments},
		{"今天一定会成交多少？", unknown},
		{"明天有哪些预约？", unknown},
		{"今天有哪些预约？以及有哪些会成交？", unknown},
	} {
		if got := identify(tc.text); got != tc.want {
			t.Errorf("identify(%q) = %s, want %s", tc.text, got, tc.want)
		}
	}
}

func TestUnavailableEvidenceUsesNoDatabase(t *testing.T) {
	service := New(nil)
	for _, tc := range []question{{Text: "客户明天会成交吗"}, {Text: "这条咨询做到哪一步了"}} {
		out, err := service.answer(context.Background(), tc, time.Now())
		if err != nil || out.Status != "insufficient_evidence" || out.Count != nil || len(out.Items) != 0 {
			t.Fatalf("unexpected answer for %q: %+v, %v", tc.Text, out, err)
		}
	}
}

func TestAppointmentDayIsBeijingTime(t *testing.T) {
	now := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	start, end := dayBounds(now)
	if !start.Equal(time.Date(2026, 12, 5, 16, 0, 0, 0, time.UTC)) || !end.Equal(start.Add(24*time.Hour)) {
		t.Fatalf("unexpected day bounds %s–%s", start, end)
	}
}

func TestProgressReadsRecordedRowsAndRequiresOwner(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatal(err)
	}
	schema := "progress_" + hex.EncodeToString(token[:])
	admin, err := pgxpool.NewWithConfig(ctx, config.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := office.New(ctx, pool, "progress test password")
	if err != nil {
		t.Fatal(err)
	}
	service := New(pool)
	const insertLead = `INSERT INTO office_leads(id,contact,scenario,goal,preferred_time,source,content_id,origin_ref,
		status,appointment_status,scheduled_at,is_test) VALUES($1,'private@example.test','private scenario','','','web','','',$2,$3,$4,$5)`
	now := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	start, end := dayBounds(now)
	for _, fixture := range []struct {
		id          string
		status      string
		appointment string
		at          any
		test        bool
	}{
		{"manual", "handoff", "none", nil, false},
		{"review", "qualified", "none", nil, false},
		{"stale", "qualified", "none", nil, false},
		{"private-test", "handoff", "none", nil, true},
		{"first", "scheduled", "scheduled", start, false},
		{"done", "completed", "completed", start.Add(time.Hour), false},
		{"fake-slot", "scheduled", "scheduled", start.Add(time.Hour), true},
		{"cancelled", "cancelled", "cancelled", start.Add(time.Hour), false},
		{"tomorrow", "scheduled", "scheduled", end, false},
	} {
		if _, err := pool.Exec(ctx, insertLead, fixture.id, fixture.status, fixture.appointment, fixture.at, fixture.test); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO office_inquiry_replies(lead_id,lead_revision,body)
		SELECT id, CASE WHEN id='stale' THEN updated_at - interval '1 hour' ELSE updated_at END,
		'{"status":"pending_review","route":"ready"}' FROM office_leads WHERE id IN ('review','stale')`); err != nil {
		t.Fatal(err)
	}
	var eventID int64
	if err := pool.QueryRow(ctx, `INSERT INTO office_lead_events(lead_id,action,note) VALUES('manual','handoff','private note')
		RETURNING id`).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO office_lead_events(lead_id,action,note)
		VALUES('review','reply_drafted',''), ('first','schedule',''), ('done','schedule',''), ('done','complete','')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		question question
		want     map[string]string
	}{
		{question{Text: "哪些在等人工"}, map[string]string{"manual": "handle_manually"}},
		{question{Text: "哪些需要我处理", LeadID: "manual"}, map[string]string{"manual": "handle_manually", "review": "review_reply"}},
		{question{Text: "今天有哪些预约"}, map[string]string{"first": "verify_appointment_outcome", "done": "delivery_recorded"}},
		{question{Text: "下一步是什么", LeadID: "manual"}, map[string]string{"manual": "handle_manually"}},
	} {
		out, err := service.answer(ctx, tc.question, now)
		if err != nil || out.Status != "known" || out.Count == nil || *out.Count != len(tc.want) || len(out.Items) != len(tc.want) {
			t.Fatalf("%+v: %+v, %v", tc.question, out, err)
		}
		for _, row := range out.Items {
			if row.NextStep != tc.want[row.LeadID] || len(row.Events) == 0 {
				t.Fatalf("incorrect next step or missing event for %+v", row)
			}
			if row.LeadID == "manual" && (row.Events[0].ID != eventID || row.Events[0].Action != "handoff") {
				t.Fatalf("handoff reference did not point to the event: %+v", row.Events)
			}
		}
	}
	for _, id := range []string{"private-test", "absent"} {
		out, err := service.answer(ctx, question{Text: "下一步是什么", LeadID: id}, now)
		if err != nil || out.Status != "insufficient_evidence" || len(out.Items) != 0 || out.Count != nil {
			t.Fatalf("non-formal lead %s: %+v, %v", id, out, err)
		}
	}
	mux := http.NewServeMux()
	app.Register(mux)
	service.Register(mux, app.RequireOwner)
	call := func(path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	const input = `{"question":"哪些在等人工"}`
	if got := call("/api/owner/progress", input, nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("unowned request status: %d", got.Code)
	}
	login := call("/api/login", `{"password":"progress test password"}`, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login failed: %s", login.Body)
	}
	got := call("/api/owner/progress", input, login.Result().Cookies())
	var parsed answer
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &parsed) != nil || len(parsed.Items) != 1 || strings.Contains(got.Body.String(), "private") {
		t.Fatalf("bad or overbroad API response: %d %s", got.Code, got.Body)
	}
	if got := call("/api/owner/progress", `{"question":"哪些在等人工","include_test":true}`, login.Result().Cookies()); got.Code != http.StatusBadRequest {
		t.Fatalf("unexpected field accepted: %d", got.Code)
	}
}
