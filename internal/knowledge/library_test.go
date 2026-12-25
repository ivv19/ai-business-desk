package knowledge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestParseOfficeExamples(t *testing.T) {
	for _, tc := range []struct {
		file string
		keys []string
	}{
		{"price-list.md", []string{"solo-outdoor", "couple-outdoor"}},
		{"booking-notes.txt", []string{"raw-photos", "reschedule"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile("../../examples/photographer/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			text, err := documentText(raw)
			if err != nil {
				t.Fatal(err)
			}
			facts, issues := parse(text)
			if len(issues) != 0 || len(facts) != len(tc.keys) {
				t.Fatalf("got %d facts and %v", len(facts), issues)
			}
			lines := strings.Split(text, "\n")
			for i, fact := range facts {
				if fact.Key != tc.keys[i] || !strings.Contains(lines[fact.Line-1], fact.Key) {
					t.Fatalf("invalid key or citation %+v", fact)
				}
			}
		})
	}
}

func TestReviewFieldsAndExactAmounts(t *testing.T) {
	text, err := documentText([]byte("\uFEFF# 第一行\r\n套餐 | solo | 单人 | 599.50 | 一人 | 基础造型\r\n套餐 | other | 规格 | 599.505 | 两人 | 价格错误\r\n须知 | solo | 原片 | 编号重复\r\n须知 | note | 改期 | 提前联系\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	facts, issues := parse(text)
	if len(facts) != 2 || facts[0].PriceMinor != 59950 || facts[0].Line != 2 || facts[1].Line != 5 {
		t.Fatalf("unexpected extracted fields %+v", facts)
	}
	if len(issues) != 2 || issues[0].Line != 3 || issues[1].Line != 4 {
		t.Fatalf("unexpected review issues %+v", issues)
	}
	if _, err := documentText([]byte{0xff}); err == nil {
		t.Fatal("invalid UTF-8 was accepted")
	}
}

func testLibrary(t *testing.T) (*Library, *pgxpool.Pool, context.Context) {
	t.Helper()
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("OFFICE_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatal(err)
	}
	name := "knowledge_" + hex.EncodeToString(token[:])
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE") })
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	lib, err := New(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return lib, pool, ctx
}

func TestPostgresUploadAndPublication(t *testing.T) {
	lib, pool, ctx := testLibrary(t)
	mux := http.NewServeMux()
	lib.Register(mux, func(next http.HandlerFunc) http.HandlerFunc { return next })
	upload := func(filename, source, visibility string, want int) Document {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(source))
		_ = form.WriteField("visibility", visibility)
		_ = form.Close()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/owner/knowledge/upload", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("upload returned %d: %s", w.Code, w.Body.String())
		}
		var doc Document
		if w.Code == http.StatusCreated {
			if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
		}
		return doc
	}
	publish := func(id string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/owner/knowledge/"+id+"/publish", strings.NewReader("{}")))
		if w.Code != want {
			t.Fatalf("publish returned %d: %s", w.Code, w.Body.String())
		}
	}
	load := func(scope Scope) []Fact {
		t.Helper()
		facts, err := Load(ctx, pool, scope)
		if err != nil {
			t.Fatal(err)
		}
		return facts
	}

	const row = "套餐 | solo-outdoor | 单人外景写真 | 599 | 单人且市区 | 60分钟"
	upload("wrong.pdf", row, "public", http.StatusBadRequest)
	draft := upload("price.md", "# 定价\n"+row, "public", http.StatusCreated)
	if draft.Status != "draft" || len(draft.Facts) != 1 || draft.Facts[0].Line != 2 || len(load(DefaultScope)) != 0 {
		t.Fatalf("draft not isolated or invalid preview: %+v", draft)
	}
	if repeat := upload("price.md", "# 定价\n"+row, "public", http.StatusCreated); repeat.ID != draft.ID {
		t.Fatal("identical re-upload created an extra version")
	}
	publish(draft.ID, http.StatusOK)
	if facts := load(DefaultScope); len(facts) != 1 || facts[0].PriceMinor != 59900 {
		t.Fatalf("incorrect active facts: %+v", facts)
	}
	for _, scope := range []Scope{{Workspace: "other", Service: DefaultScope.Service}, {Workspace: DefaultScope.Workspace, Service: "other"}} {
		if len(load(scope)) != 0 {
			t.Fatalf("cross-scope facts returned for %+v", scope)
		}
	}
	broken := upload("price.md", "套餐 | solo-outdoor | 单人外景写真 | 面议 | 单人且市区 | 60分钟", "public", http.StatusCreated)
	publish(broken.ID, http.StatusConflict)
	update := upload("price.md", strings.Replace(row, "599", "699", 1), "public", http.StatusCreated)
	if update.Version != draft.Version+2 || len(load(DefaultScope)) != 1 || load(DefaultScope)[0].PriceMinor != 59900 {
		t.Fatal("draft update replaced the approved offer before review")
	}
	publish(update.ID, http.StatusOK)
	publish(update.ID, http.StatusOK)
	publish(draft.ID, http.StatusConflict)
	if facts := load(DefaultScope); len(facts) != 1 || facts[0].PriceMinor != 69900 || facts[0].Version != update.Version {
		t.Fatalf("old version still active: %+v", facts)
	}
	private := upload("internal.txt", "须知 | staff-only | 内部备注 | 仅供联系人确认", "internal", http.StatusCreated)
	publish(private.ID, http.StatusOK)
	conflicting := upload("other-price.md", row, "public", http.StatusCreated)
	publish(conflicting.ID, http.StatusOK)
	facts := load(DefaultScope)
	if len(facts) != 2 || facts[0].Key != facts[1].Key || facts[0].PriceMinor == facts[1].PriceMinor {
		t.Fatalf("internal data escaped or conflicting sources were hidden: %+v", facts)
	}
}
