package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/office"
)

func TestPostgresContentImpact(t *testing.T) {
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
	schema := pgx.Identifier{"studio_impact_" + strconv.FormatInt(time.Now().UnixNano(), 36)}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("cleanup test schema: %v", err)
		}
	}()
	conf, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conf.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const password = "synthetic-studio-impact-test"
	app, err := office.New(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	studio, err := New(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	studio.Register(mux, app.RequireOwner)
	server := httptest.NewServer(mux)
	defer server.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	request := func(method, path string, input any, want int, out any) {
		t.Helper()
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s returned HTTP %d, want %d: %s", method, path, resp.StatusCode, want, body)
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}

	const contentEndpoint = "/api/owner/content"
	request(http.MethodGet, contentEndpoint+"/unregistered/impact", nil, http.StatusUnauthorized, nil)
	request(http.MethodPost, "/api/login", map[string]string{"password": password}, http.StatusOK, nil)
	request(http.MethodGet, contentEndpoint+"/unregistered/impact", nil, http.StatusNotFound, nil)

	makeContent := func(channel string) Draft {
		t.Helper()
		var draft Draft
		request(http.MethodPost, contentEndpoint, Brief{
			Channel: channel, Title: "接待验证样例", Topic: "预约流程", Audience: "接单者",
			CustomerProfile: "首次咨询客户", Scene: "来不及回复",
			Proof: "合成流程示例", CTA: "提交需求",
		}, http.StatusCreated, &draft)
		actions := contentEndpoint + "/" + draft.ID + "/actions"
		request(http.MethodPost, actions, action{Action: "approve"}, http.StatusOK, nil)
		request(http.MethodPost, actions, action{Action: "publish", Link: "https://example.test/" + channel}, http.StatusOK, nil)
		return draft
	}
	douyin, wechat := makeContent("douyin"), makeContent("wechat")
	request(http.MethodPost, contentEndpoint+"/"+douyin.ID+"/actions",
		action{Action: "measure", Views: 200, Inquiries: 80, Qualified: 40}, http.StatusOK, nil)

	makeLead := func(key, source, contentID string, owner, test bool) string {
		t.Helper()
		input := map[string]any{
			"request_key": key, "contact": key + "@example.test", "scenario": "合成咨询",
			"source": source, "content_id": contentID,
		}
		endpoint := "/api/leads"
		if owner {
			endpoint = "/api/owner/leads"
			input["is_test"] = test
			input["origin_ref"] = "合成登记凭据"
		}
		var lead struct {
			ID string `json:"id"`
		}
		request(http.MethodPost, endpoint, input, http.StatusCreated, &lead)
		return lead.ID
	}
	operatorID := makeLead("impact-douyin-operator", "douyin", douyin.ID, true, false)
	makeLead("impact-douyin-visitor", "douyin", douyin.ID, false, false)
	makeLead("impact-douyin-test", "douyin", douyin.ID, true, true)
	makeLead("impact-wechat-operator", "wechat", wechat.ID, true, false)
	legacyID := makeLead("impact-legacy", "unknown", "", true, false)
	// Model a pre-upgrade record with a content ID and no evidence about who supplied it.
	if _, err := db.Exec(ctx, "UPDATE office_leads SET content_id=$1 WHERE id=$2", douyin.ID, legacyID); err != nil {
		t.Fatal(err)
	}

	leadAction := func(key, action string, more map[string]any) {
		t.Helper()
		input := map[string]any{"request_key": key, "action": action}
		for k, v := range more {
			input[k] = v
		}
		request(http.MethodPost, "/api/owner/leads/"+operatorID+"/actions", input, http.StatusOK, nil)
	}
	leadAction("impact-qualify", "qualify", nil)
	leadAction("impact-book-first", "schedule", map[string]any{"scheduled_at": "2026-12-15T09:00:00Z"})
	leadAction("impact-book-second", "schedule", map[string]any{"scheduled_at": "2026-12-15T10:00:00Z"})
	leadAction("impact-complete", "complete", map[string]any{"note": "合成诊断已经交付"})

	type totals struct {
		Inquiries int `json:"inquiries"`
		Qualified int `json:"qualified"`
		Booked    int `json:"booked"`
		Completed int `json:"completed"`
	}
	type report struct {
		Operator totals `json:"operator_recorded"`
		Visitor  totals `json:"visitor_provided"`
		Unknown  totals `json:"unknown"`
	}
	expect := func(draft Draft, want report) {
		t.Helper()
		var actual report
		request(http.MethodGet, contentEndpoint+"/"+draft.ID+"/impact", nil, http.StatusOK, &actual)
		if actual != want {
			t.Fatalf("%s impact = %+v, want %+v", draft.Channel, actual, want)
		}
	}
	converted := totals{Inquiries: 1, Qualified: 1, Booked: 1, Completed: 1}
	one := totals{Inquiries: 1}
	expect(douyin, report{Operator: converted, Visitor: one, Unknown: one})
	expect(wechat, report{Operator: totals{Inquiries: 1}})

	actionEndpoint := "/api/owner/leads/" + operatorID + "/actions"
	request(http.MethodPost, actionEndpoint, map[string]any{
		"request_key": "impact-missing-note", "action": "attribute_content", "content_id": wechat.ID,
	}, http.StatusBadRequest, nil)
	request(http.MethodPost, actionEndpoint, map[string]any{
		"request_key": "impact-not-published", "action": "attribute_content", "content_id": "missing",
		"note": "合成的未发布编号",
	}, http.StatusConflict, nil)
	correction := map[string]any{"content_id": wechat.ID, "note": "咨询者补充了关联作品的依据"}
	leadAction("impact-correct-content", "attribute_content", correction)
	leadAction("impact-correct-content", "attribute_content", correction)
	expect(douyin, report{Visitor: one, Unknown: one})
	converted.Inquiries = 2
	expect(wechat, report{Operator: converted})

	leadAction("impact-clear-content", "attribute_content", map[string]any{
		"content_id": "", "note": "确认没有直接归因",
	})
	expect(wechat, report{Operator: totals{Inquiries: 1}})
	var detail struct {
		Lead   office.Lead    `json:"lead"`
		Events []office.Event `json:"events"`
	}
	request(http.MethodGet, "/api/owner/leads/"+operatorID, nil, http.StatusOK, &detail)
	if detail.Lead.Source != "douyin" || detail.Lead.ContentID != "" || detail.Lead.ContentEvidence != "unknown" {
		t.Fatalf("content correction rewrote source or retained attribution: %+v", detail.Lead)
	}
	var operations int
	for _, event := range detail.Events {
		if event.Action == "attribute_content" {
			operations++
		}
	}
	if operations != 2 {
		t.Fatalf("want one correction and one removal, got %d attribution events", operations)
	}
}
