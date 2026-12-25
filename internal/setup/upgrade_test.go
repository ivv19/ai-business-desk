package setup_test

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
	"pet-grooming-agent/internal/office"
	"pet-grooming-agent/internal/setup"
	"pet-grooming-agent/internal/studio"
)

func TestExistingWorkbenchSurvivesSetupUpgrade(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL to run on an isolated PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := pgx.Identifier{"setup_upgrade_" + time.Now().UTC().Format("150405000000000")}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const password = "legacy-test-only-password"
	app, err := office.New(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := studio.New(ctx, db, nil); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux)
	call := func(handler http.Handler, method, path, body string, cookie *http.Cookie, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, code, res.Body.String())
		}
		return res
	}
	auth := call(mux, "POST", "/api/login", `{"password":"legacy-test-only-password"}`, nil, http.StatusOK)
	cookie := auth.Result().Cookies()[0]
	created := call(mux, "POST", "/api/leads",
		`{"request_key":"existing-lead-one","contact":"legacy@example.test","scenario":"原工作台记录"}`, nil, http.StatusCreated)
	var receipt struct{ ID string }
	if err := json.Unmarshal(created.Body.Bytes(), &receipt); err != nil || receipt.ID == "" {
		t.Fatalf("invalid legacy receipt: %v", err)
	}
	onboarding, err := setup.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	onboarding.Register(mux, app.RequireOwner)
	guarded := onboarding.Guard(mux, app.RequireOwner)
	access := call(guarded, "GET", "/api/owner/setup", "", cookie, http.StatusOK)
	var state struct {
		Stage   string
		CanOpen bool `json:"can_open_workbench"`
	}
	if err := json.Unmarshal(access.Body.Bytes(), &state); err != nil || state.Stage != "identity" || !state.CanOpen {
		t.Fatalf("legacy workspace should remain usable: %+v, %v", state, err)
	}
	call(guarded, "GET", "/api/service", "", nil, http.StatusOK)
	call(guarded, "GET", "/api/owner/leads/"+receipt.ID, "", cookie, http.StatusOK)
	call(guarded, "POST", "/api/owner/setup/trial", `{"task":"请试跑","business_notes":"服务名称：既有服务"}`, cookie, http.StatusConflict)
	if _, err := setup.New(ctx, db); err != nil {
		t.Fatalf("initial migration did not survive restart: %v", err)
	}
	call(guarded, "GET", "/api/owner/leads/"+receipt.ID, "", cookie, http.StatusOK)
}
