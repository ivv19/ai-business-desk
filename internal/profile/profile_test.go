package profile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProfileValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*fields)
		valid bool
	}{
		{"business scene can have a supplement", func(v *fields) { v.SceneNotes = "摄影预约\n上门可商议" }, true},
		{"missing name", func(v *fields) { v.Name = "　" }, false},
		{"duplicate scene", func(v *fields) { v.Scenes = []string{"photography", "photography"} }, false},
		{"missing scene", func(v *fields) { v.Scenes = nil }, false},
		{"profile can be saved before trying a task", func(v *fields) { v.Goal = "" }, true},
		{"unknown goal", func(v *fields) { v.Goal = "publish_now" }, false},
		{"unknown channel", func(v *fields) { v.Channel = "third_party" }, false},
		{"unknown reply style", func(v *fields) { v.ReplyStyle = "overclaim" }, false},
		{"unknown customer type", func(v *fields) { v.CustomerTypes = []string{"other"} }, false},
		{"unknown acquisition style", func(v *fields) { v.AcquisitionStyle = "other" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := fields{Name: " 小林 ", Scenes: []string{"photography"}, Goal: "reply"}
			tc.edit(&value)
			if message := value.normalize(); (message == "") != tc.valid {
				t.Fatalf("normalize returned %q", message)
			}
			if tc.valid && (value.Name != "小林" || value.Channel != "undecided" || value.CustomerTypes == nil) {
				t.Fatalf("normalization failed: %+v", value)
			}
		})
	}
}

func TestPostgresOwnerProfileRoundTrip(t *testing.T) {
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
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"desk_profile_test_" + hex.EncodeToString(suffix[:])}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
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
	const path = "/api/owner/profile"
	app, err := New(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.Register(mux, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-Owner") == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	})
	call := func(method string, authorized bool, body []byte, expected int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
		if authorized {
			request.Header.Set("X-Test-Owner", "yes")
		}
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != expected {
			t.Fatalf("%s returned %d, want %d: %s", method, recorder.Code, expected, recorder.Body)
		}
		return recorder
	}
	call(http.MethodGet, false, nil, http.StatusUnauthorized)
	call(http.MethodPut, false, nil, http.StatusUnauthorized)
	read := func(recorder *httptest.ResponseRecorder) response {
		t.Helper()
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("profile must not be cached")
		}
		var value response
		if err := json.NewDecoder(recorder.Body).Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if got := read(call(http.MethodGet, true, nil, http.StatusOK)); got.Profile != nil {
		t.Fatalf("expected a new profile: %+v", got)
	}
	input := fields{
		Name: "小林", Contact: "photo@example.test", Scenes: []string{"photography", "creative"},
		SceneNotes: "提供外景约拍", Goal: "acquisition", Channel: "web", ReplyStyle: "warm",
		CustomerTypes: []string{"local", "individual"}, AcquisitionStyle: "consultative",
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	saved := read(call(http.MethodPut, true, raw, http.StatusOK))
	if saved.Profile == nil || !reflect.DeepEqual(saved.Profile.fields, input) ||
		saved.Profile.UpdatedAt.IsZero() || saved.Estimate == "" {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}
	if fetched := read(call(http.MethodGet, true, nil, http.StatusOK)); !reflect.DeepEqual(fetched, saved) {
		t.Fatalf("fetched profile does not match persisted data: %+v", fetched)
	}
	call(http.MethodPut, true, []byte(`{"name":"不应覆盖","scenes":["invalid"],"goal":"reply"}`), http.StatusBadRequest)
	if fetched := read(call(http.MethodGet, true, nil, http.StatusOK)); !reflect.DeepEqual(fetched, saved) {
		t.Fatal("invalid profile attempt changed saved data")
	}
}
