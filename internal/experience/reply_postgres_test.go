package experience

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/office"
)

func TestPostgresReplyPreviewReadsOnlyApprovedKnowledge(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("OFFICE_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatal(err)
	}
	name := "reply_preview_" + hex.EncodeToString(token[:])
	schema := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("test schema cleanup: %v", err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	const password = "synthetic-reply-preview"
	app, err := office.New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	library, err := knowledge.New(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	library.Register(mux, app.RequireOwner)
	New(pool).Register(mux, app.RequireOwner)

	var cookie *http.Cookie
	call := func(path, contentType string, body io.Reader, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, body)
		req.Header.Set("Content-Type", contentType)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s returned %d want %d: %s", path, res.Code, expected, res.Body)
		}
		return res
	}
	const previewRoute = "/api/owner/experience/reply"
	const inquiry = `{"question":"原片会一起发吗？", "style":"concise", "scene":"photography"}`
	call(previewRoute, "application/json", strings.NewReader(inquiry), http.StatusUnauthorized)
	cookies := call("/api/login", "application/json", strings.NewReader(`{"password":"`+password+`"}`), http.StatusOK).Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("login did not set an owner session")
	}
	cookie = cookies[0]
	upload := func(filename, visibility, title, text string) knowledge.Document {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		entry, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(entry, "须知 | raw-photos | "+title+" | "+text)
		_ = form.WriteField("visibility", visibility)
		_ = form.Close()
		var result knowledge.Document
		res := call("/api/owner/knowledge/upload", form.FormDataContentType(), &body, http.StatusCreated)
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	publish := func(f knowledge.Document) {
		t.Helper()
		call("/api/owner/knowledge/"+f.ID+"/publish", "application/json", strings.NewReader("{}"), http.StatusOK)
	}
	preview := func() replyPreview {
		t.Helper()
		res := call(previewRoute, "application/json", strings.NewReader(inquiry), http.StatusOK)
		var value replyPreview
		if err := json.Unmarshal(res.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	private := upload("内部须知.txt", "internal", "原片交付", "仅内部沟通办法。")
	publish(private)
	draft := upload("对外须知.txt", "public", "原片交付", "交付 JPEG，不提供 RAW。")
	if got := preview(); got.Status != "needs_confirmation" || len(got.References) != 0 {
		t.Fatalf("preview exposed review drafts or internal policy: %+v", got)
	}
	publish(draft)
	if got := preview(); got.Status != "grounded" || got.Reply != "交付 JPEG，不提供 RAW。" ||
		len(got.References) != 1 || got.References[0].Filename != draft.Filename || got.References[0].Line != 1 {
		t.Fatalf("preview should ground in published facts: %+v", got)
	}
	var leads int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM office_leads").Scan(&leads); err != nil || leads != 0 {
		t.Fatalf("preview created customer records, count=%d err=%v", leads, err)
	}
}
