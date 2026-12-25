package office

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresLeadQueries(t *testing.T) {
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
	schema := pgx.Identifier{"office_queries_" + random}.Sanitize()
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

	const password = "synthetic-lead-query-test"
	app, err := New(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
		INSERT INTO office_leads
			(id, contact, scenario, goal, preferred_time, source, content_id, origin_ref, status, is_test, created_at)
		VALUES
			('oldest','MATCH%_old','query fixture','','','wechat','','','qualified',false,'2026-01-01T00:00:00Z'),
			('decoy','matchABold','query fixture','','','wechat','','','closed',false,'2026-01-02T00:00:00Z'),
			('scheduled','scheduled fixture','query fixture','','','douyin','','','scheduled',false,'2026-01-03T00:00:00Z'),
			('completed','completed fixture','query fixture','','','wechat','','','completed',false,'2026-01-04T00:00:00Z'),
			('test','test fixture','query fixture','','','wechat','','','new',true,'2026-01-05T00:00:00Z')`)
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
	const base = "/api/owner/leads"
	get := func(path string, want int, target any) {
		t.Helper()
		resp, err := client.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s: expected HTTP %d, got %d: %s", path, want, resp.StatusCode, body)
		}
		if target != nil {
			if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
				t.Fatal(err)
			}
		}
	}
	get(base+"/summary", http.StatusUnauthorized, nil)
	login, err := client.Post(server.URL+"/api/login", "application/json",
		strings.NewReader(`{"password":"`+password+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login failed: HTTP %d", login.StatusCode)
	}

	cases := []struct {
		query, id string
	}{
		{"?limit=1", "test"},
		{"?limit=1&include_tests=false", "completed"},
		{"?limit=1&include_tests=false&offset=1", "scheduled"},
		{"?limit=1&q=" + url.QueryEscape("match%_old"), "oldest"},
		{"?limit=1&status=qualified&source=wechat", "oldest"},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			var leads []Lead
			get(base+tc.query, http.StatusOK, &leads)
			if len(leads) != 1 || leads[0].ID != tc.id {
				t.Fatalf("want only %q, got %+v", tc.id, leads)
			}
		})
	}
	var noMatches []Lead
	get(base+"?status=qualified&source=douyin", http.StatusOK, &noMatches)
	if len(noMatches) != 0 {
		t.Fatalf("filters must match together: %+v", noMatches)
	}
	var summary struct {
		Pending   int `json:"pending"`
		Scheduled int `json:"scheduled"`
		Completed int `json:"completed"`
	}
	get(base+"/summary", http.StatusOK, &summary)
	if summary.Pending != 1 || summary.Scheduled != 1 || summary.Completed != 1 {
		t.Fatalf("expected one real lead per summary group, got %+v", summary)
	}
}
