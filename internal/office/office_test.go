package office

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOwnerTokenAndOrigin(t *testing.T) {
	a := &App{}
	now := time.Unix(1700000000, 0)
	payload := "1700000100~nonce"
	token := payload + "." + a.signature(payload)
	if !a.tokenValid(token, now) {
		t.Fatal("valid owner token denied")
	}
	if a.tokenValid(token+"1", now) || a.tokenValid(token, now.Add(time.Hour)) {
		t.Fatal("tampered or expired token accepted")
	}
	r := httptest.NewRequest(http.MethodPost, "http://example.test", nil)
	r.Header.Set("Origin", "https://another.test")
	if sameOrigin(r) {
		t.Fatal("foreign origin accepted")
	}
	r.Header.Set("Origin", "http://example.test")
	if !sameOrigin(r) {
		t.Fatal("same origin denied")
	}
}

func TestPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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
	schema := pgx.Identifier{"office_test_" + random}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("cleanup test schema: %v", err)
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
	const password = "synthetic-test-owner-attested"
	start := func() *httptest.Server {
		t.Helper()
		a, err := New(ctx, db, password)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		a.Register(mux)
		return httptest.NewServer(mux)
	}
	srv := start()
	defer srv.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	type result struct {
		status int
		body   []byte
		err    error
	}
	request := func(method, route string, body any) result {
		data, err := json.Marshal(body)
		if err != nil {
			return result{err: err}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+route, bytes.NewReader(data))
		if err != nil {
			return result{err: err}
		}
		r.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(r)
		if err != nil {
			return result{err: err}
		}
		defer resp.Body.Close()
		buffer := bytes.NewBuffer(nil)
		_, err = buffer.ReadFrom(resp.Body)
		return result{resp.StatusCode, buffer.Bytes(), err}
	}
	check := func(want int, got result) []byte {
		t.Helper()
		if got.err != nil || got.status != want {
			t.Fatalf("want HTTP %d, got %d: %s (%v)", want, got.status, got.body, got.err)
		}
		return got.body
	}
	readLead := func(body []byte) Lead {
		t.Helper()
		var lead Lead
		if err := json.Unmarshal(body, &lead); err != nil {
			t.Fatal(err)
		}
		return lead
	}
	check(http.StatusUnauthorized, request(http.MethodGet, "/api/owner/leads", nil))
	check(http.StatusOK, request(http.MethodPost, "/api/login", map[string]string{"password": password}))
	check(http.StatusOK, request(http.MethodGet, "/api/service", nil))

	input := leadInput{RequestKey: "web-1", Contact: "replay-test@example.com", Scenario: "需要简化业务接待", Source: "wechat"}
	first := readLead(check(http.StatusCreated, request(http.MethodPost, "/api/leads", input)))
	if first.ID == "" || first.Contact != "" {
		t.Fatalf("customer receipt has unexpected fields: %+v", first)
	}
	replay := readLead(check(http.StatusCreated, request(http.MethodPost, "/api/leads", input)))
	if replay.ID != first.ID {
		t.Fatalf("request replay created another lead: %s", replay.ID)
	}
	input.Scenario += "（变更）"
	check(http.StatusConflict, request(http.MethodPost, "/api/leads", input))
	input.RequestKey = "web-2"
	second := readLead(check(http.StatusCreated, request(http.MethodPost, "/api/leads", input)))

	action := func(id, key, action, at, note string) result {
		return request(http.MethodPost, "/api/owner/leads/"+id+"/actions",
			actionInput{RequestKey: key, Action: action, ScheduledAt: at, Note: note})
	}
	slot := "2031-07-06T08:30:00Z"
	check(http.StatusConflict, action(first.ID, "ahead", "schedule", slot, ""))
	for _, lead := range []Lead{first, second} {
		check(http.StatusOK, action(lead.ID, "qualify", "qualify", "", ""))
	}
	slotResults := make(chan result, 2)
	var wg sync.WaitGroup
	for _, lead := range []Lead{first, second} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			slotResults <- action(id, "schedule", "schedule", slot, "")
		}(lead.ID)
	}
	wg.Wait()
	close(slotResults)
	winners, losers := 0, 0
	var winner Lead
	for result := range slotResults {
		switch {
		case result.status == http.StatusOK:
			winners++
			winner = readLead(check(http.StatusOK, result))
		case result.status == http.StatusConflict && strings.Contains(string(result.body), "slot_unavailable"):
			losers++
		default:
			t.Fatalf("unexpected scheduling result %+v", result)
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("expected one appointment per slot, got %d winners and %d conflicts", winners, losers)
	}

	check(http.StatusBadRequest, action(winner.ID, "missing-note", "complete", "", ""))
	check(http.StatusOK, action(winner.ID, "delivered", "complete", "", "已向客户提供建议书。"))
	for i, step := range []string{"invite", "accept", "activate"} {
		check(http.StatusOK, action(winner.ID, fmt.Sprintf("pilot-%d", i), step, "", "客户已确认，完成启用流程。"))
	}
	payment := request(http.MethodPost, "/api/owner/leads/"+winner.ID+"/actions",
		actionInput{RequestKey: "payment", Action: "payment", AmountMinor: 5000})
	finished := readLead(check(http.StatusOK, payment))
	if finished.AppointmentStatus != "completed" || finished.PilotStatus != "activated" || finished.AmountMinor != 5000 {
		t.Fatalf("final lead differs from completed result: %+v", finished)
	}

	check(http.StatusOK, request(http.MethodPost, "/api/owner/service/unpublish", nil))
	check(http.StatusNotFound, request(http.MethodGet, "/api/service", nil))
	input.RequestKey = "closed-public-intake"
	check(http.StatusNotFound, request(http.MethodPost, "/api/leads", input))
	check(http.StatusOK, request(http.MethodPost, "/api/owner/service/publish", nil))
	versionsBody := check(http.StatusOK, request(http.MethodGet, "/api/owner/service/versions", nil))
	var versions []Service
	if err := json.Unmarshal(versionsBody, &versions); err != nil || len(versions) != 2 || versions[0].Version != 2 {
		t.Fatalf("service history missing prior versions: %s (%v)", versionsBody, err)
	}
	srv.Close()
	srv = start()
	defer srv.Close()
	check(http.StatusOK, request(http.MethodPost, "/api/login", map[string]string{"password": password}))
	body := check(http.StatusOK, request(http.MethodGet, "/api/owner/leads/"+winner.ID, nil))
	var detail struct {
		Lead   Lead    `json:"lead"`
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(body, &detail); err != nil || detail.Lead.PilotStatus != "activated" ||
		detail.Lead.SourceEvidence != "self_reported" || detail.Lead.ServiceVersion != 1 || len(detail.Events) != 8 {
		t.Fatalf("unexpected detail after restart: %s (%v)", body, err)
	}
}
