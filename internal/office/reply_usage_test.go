package office

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReplyUsageRejectsInvalidScope(t *testing.T) {
	for _, query := range []string{"?scope=all", "?scope=test&scope=live"} {
		rec := httptest.NewRecorder()
		(&App{}).replyUsage(rec, httptest.NewRequest(http.MethodGet, "/api/owner/reply-usage"+query, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("query %q returned %d", query, rec.Code)
		}
	}
}

func TestPostgresReplyUsage(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	key, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_usage_" + key}.Sanitize()
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		t.Fatal(err)
	}
	app := &App{pool: pool}
	report := func(query string) replyUsageReport {
		t.Helper()
		rec := httptest.NewRecorder()
		app.replyUsage(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/owner/reply-usage"+query, nil))
		var result replyUsageReport
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Examples == nil ||
			strings.Contains(rec.Body.String(), "private") {
			t.Fatalf("unexpected response %d %s", rec.Code, rec.Body)
		}
		return result
	}
	if result := report(""); result.Unchanged+result.Edited+result.Handoff != 0 || len(result.Examples) != 0 {
		t.Fatal(result)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO office_leads(id,contact,scenario,goal,preferred_time,source,content_id,origin_ref,is_test)
		VALUES ('a','private name','private message','','','manual','','',false),
		       ('b','private name','private message','','','manual','','',true)`); err != nil {
		t.Fatal(err)
	}
	start := outreachDay(time.Now()).AddDate(0, 0, -29)
	if _, err := pool.Exec(ctx, `
		INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		VALUES ('a','reply_approved','private','{"draft_id":"first"}',$1),
		       ('a','reply_approved','private','{"draft_id":"first"}',$1),
		       ('a','reply_handoff','private','{"draft_id":"second"}',$1),
		       ('a','reply_approved','private','{"draft_id":"old"}',$1::timestamptz - interval '1 microsecond'),
		       ('a','reply_approved','private','{"draft_id":"future"}',now() + interval '1 day'),
		       ('a','reply_drafted','private','{"draft_id":"pending"}',$1),
		       ('b','reply_approved','private','{"draft_id":"first","edited":true,"original_reply":"试写","reply":"演练"}',$1)`, start); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		SELECT 'a','reply_approved','private',jsonb_build_object('draft_id','edit-'||i,'edited',true,
			'original_reply','原稿'||i,'reply','修改'||i), $1::timestamptz + interval '1 hour'
		FROM generate_series(1,6) i ORDER BY i`, start); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "?scope=live"} {
		live := report(query)
		if live.Unchanged != 1 || live.Edited != 6 || live.Handoff != 1 || len(live.Examples) != 5 ||
			live.Examples[0].Original != "原稿6" || live.Examples[4].Approved != "修改2" ||
			!live.Examples[0].At.Equal(start.Add(time.Hour)) {
			t.Fatal(live)
		}
	}
	test := report("?scope=test")
	if test.Unchanged != 0 || test.Edited != 1 || test.Handoff != 0 ||
		len(test.Examples) != 1 || test.Examples[0].Approved != "演练" {
		t.Fatal(test)
	}
}
