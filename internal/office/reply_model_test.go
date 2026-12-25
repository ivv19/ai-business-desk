package office

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/model"
)

func TestPostgresReplyModelLifecycle(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL for isolated PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	id, err := randomID()
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"office_reply_model_test_" + id}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	// While the model is processing, a new customer message must be able to
	// reach PostgreSQL even when only a single connection is available.
	config.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const password = "synthetic-test-model-owner"
	app, err := New(ctx, pool, password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := knowledge.New(ctx, pool); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO knowledge_documents
		(id,workspace,service,slug,filename,version,visibility,status,source_text,facts,issues,published_at)
		VALUES ('demo','default','default','policy','policy.txt',1,'public','published','已确认事实',$1,'[]'::jsonb,now())`,
		[]knowledge.Fact{{ID: "p1", Key: "raw-photos", Kind: "policy", Title: "原片交付", Text: "全送 JPEG。",
			Line: 2, Version: 1, Filename: "policy.txt", DocumentID: "demo"}})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	providerStarted := make(chan struct{}, 1)
	providerResume := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(data, []byte("private-contact-001")) {
			t.Error("provider got unreadable content or an unrelated contact field")
		}
		content := `{"topics":[{"intent":"book","evidence":"相机直接拍下来的"},{"intent":"price","evidence":"相机直接拍下来的"},{"intent":"raw_files","evidence":"相机直接拍下来的"}],"service":null,"requested_date":null,"requested_time":null}`
		if bytes.Contains(data, []byte("阻塞模型")) {
			providerStarted <- struct{}{}
			select {
			case <-providerResume:
			case <-r.Context().Done():
				return
			}
		}
		if bytes.Contains(data, []byte("模拟模型故障")) {
			http.Error(w, "模型内部信息", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": content},
		}}})
	}))
	defer provider.Close()
	client, err := model.New(model.Config{BaseURL: provider.URL, Model: "fixture", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	app.SetReplyModel(client)
	mux := http.NewServeMux()
	app.Register(mux)
	var cookie *http.Cookie
	call := func(method, endpoint string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		req := httptest.NewRequestWithContext(ctx, method, "http://example.test"+endpoint, bytes.NewReader(data))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res
	}
	check := func(want int, got *httptest.ResponseRecorder) []byte {
		t.Helper()
		if got.Code != want {
			t.Fatalf("want HTTP %d, got %d: %s", want, got.Code, got.Body)
		}
		return got.Body.Bytes()
	}
	check(http.StatusUnauthorized, call(http.MethodPost, "/api/owner/leads/private/reply", replyGenerateRequest{
		RequestKey: "before-login", UseModel: true,
	}))
	login := call(http.MethodPost, "/api/login", map[string]string{"password": password})
	check(http.StatusOK, login)
	cookie = login.Result().Cookies()[0]
	createLead := func(key, scenario string) string {
		t.Helper()
		var lead Lead
		body := check(http.StatusCreated, call(http.MethodPost, "/api/owner/leads", leadInput{
			RequestKey: key, Contact: "private-contact-001", Scenario: scenario,
		}))
		if err := json.Unmarshal(body, &lead); err != nil {
			t.Fatal(err)
		}
		return "/api/owner/leads/" + lead.ID
	}
	readDraft := func(body []byte) replyDraft {
		t.Helper()
		var reply replyResponse
		if err := json.Unmarshal(body, &reply); err != nil || reply.Draft == nil {
			t.Fatalf("invalid draft: %s (%v)", body, err)
		}
		return *reply.Draft
	}
	first := createLead("model-explicit-lead", "相机直接拍下来的会给吗？")
	check(http.StatusBadRequest, call(http.MethodPost, first+"/reply", replyGenerateRequest{UseModel: true}))
	plain := readDraft(check(http.StatusOK, call(http.MethodPost, first+"/reply", replyGenerateRequest{RequestKey: "plain"})))
	check(http.StatusConflict, call(http.MethodPost, first+"/reply", replyGenerateRequest{RequestKey: "plain", UseModel: true}))
	if calls.Load() != 0 || plain.ModelIntent != nil || strings.Contains(plain.Reply, "JPEG") {
		t.Fatal("unexpected implicit model use")
	}
	optedIn := replyGenerateRequest{RequestKey: "with-model", UseModel: true}
	response := check(http.StatusOK, call(http.MethodPost, first+"/reply", optedIn))
	assisted := readDraft(response)
	if assisted.ModelIntent == nil || assisted.ModelIntent.Status != "used" || len(assisted.References) != 1 ||
		!strings.Contains(assisted.Reply, "JPEG") || assisted.AppointmentStatus != "none" ||
		strings.Contains(assisted.Reply, "档期") || strings.Contains(assisted.Reply, "报价") ||
		bytes.Contains(response, []byte("model_input_hash")) || bytes.Contains(response, []byte("相机直接拍下来的")) {
		t.Fatalf("unexpected model influence or private data: %s", response)
	}
	replayed := check(http.StatusOK, call(http.MethodPost, first+"/reply", optedIn))
	if calls.Load() != 1 || !bytes.Equal(response, replayed) {
		t.Fatal("provider called again on completed receipt replay")
	}
	repeated := readDraft(check(http.StatusOK, call(http.MethodPost, first+"/reply",
		replyGenerateRequest{RequestKey: "another-tab", UseModel: true})))
	if calls.Load() != 1 || repeated.ID != assisted.ID {
		t.Fatal("the current successful intent was not reused across request keys")
	}
	current := readDraft(check(http.StatusOK, call(http.MethodGet, first+"/reply", nil)))
	if !current.BasisCurrent || calls.Load() != 1 {
		t.Fatal("reading the saved intent snapshot called the provider or changed it")
	}
	activity := check(http.StatusOK, call(http.MethodGet, first, nil))
	if !bytes.Contains(activity, []byte(`"model_intent":{"status":"used"`)) || bytes.Contains(activity, []byte("model_input_hash")) {
		t.Fatal("could not audit the model status without exposing the private snapshot hash")
	}
	check(http.StatusOK, call(http.MethodPost, first+"/reply/approve", replyReviewRequest{
		RequestKey: "approve-local", DraftID: assisted.ID,
	}))
	if calls.Load() != 1 {
		t.Fatal("review unexpectedly called provider")
	}

	fallback := createLead("model-fallback-lead", "模拟模型故障；原片怎么给？")
	fallbackDraft := readDraft(check(http.StatusOK, call(http.MethodPost, fallback+"/reply", optedIn)))
	if fallbackDraft.ModelIntent == nil || fallbackDraft.ModelIntent.Status != "unavailable" || !strings.Contains(fallbackDraft.Reply, "JPEG") {
		t.Fatal("provider failure was not recoverable from current rules")
	}

	stale := createLead("model-stale-lead", "阻塞模型；相机直接拍下来的会给吗？")
	waiting := make(chan *httptest.ResponseRecorder, 1)
	go func() { waiting <- call(http.MethodPost, stale+"/reply", optedIn) }()
	select {
	case <-providerStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not receive explicit model request")
	}
	check(http.StatusCreated, call(http.MethodPost, stale+"/followup-events", followupEventInput{
		RequestKey: "reply-changed", Kind: "customer_reply", Note: "我改问新周末的档期。",
	}))
	providerResume <- struct{}{}
	if result := check(http.StatusConflict, <-waiting); !bytes.Contains(result, []byte("reply_input_changed")) {
		t.Fatal("model output was not rejected when the input changed")
	}
	if current := check(http.StatusOK, call(http.MethodGet, stale+"/reply", nil)); !bytes.Contains(current, []byte(`"draft":null`)) {
		t.Fatal("stale provider output was persisted")
	}

	t.Run("automatic local drafts", func(t *testing.T) {
		providerCalls := calls.Load()
		record := func(path, key, kind, text string) {
			check(http.StatusCreated, call(http.MethodPost, path+"/followup-events", followupEventInput{
				RequestKey: key, Kind: kind, Note: text,
			}))
		}
		runQueue := func() {
			t.Helper()
			if _, err := pool.Exec(ctx, `UPDATE office_reply_jobs SET ready_at=now()`); err != nil {
				t.Fatal(err)
			}
			if err := app.prepareInboxReplyBatch(ctx); err != nil {
				t.Fatal(err)
			}
		}
		var receipt leadReceipt
		customer := leadInput{RequestKey: "new-site-inquiry", Contact: "site-customer@example.test", Scenario: "请问原片怎么给？"}
		if err := json.Unmarshal(check(http.StatusCreated, call(http.MethodPost, "/api/leads", customer)), &receipt); err != nil || receipt.ID == "" {
			t.Fatalf("invalid public receipt: %+v (%v)", receipt, err)
		}
		check(http.StatusCreated, call(http.MethodPost, "/api/leads", customer))
		path := "/api/owner/leads/" + receipt.ID
		runQueue()
		automatic := readDraft(check(http.StatusOK, call(http.MethodGet, path+"/reply", nil)))
		if !automatic.Automatic || automatic.Status != "pending_review" || automatic.ModelIntent != nil || !strings.Contains(automatic.Reply, "JPEG") {
			t.Fatalf("website message did not create a verified local version: %+v", automatic)
		}
		check(http.StatusOK, call(http.MethodPost, path+"/reply/approve", replyReviewRequest{RequestKey: "approve-auto", DraftID: automatic.ID}))
		record(path, "ack", "customer_reply", "好的，谢谢！")
		runQueue()
		unchanged := readDraft(check(http.StatusOK, call(http.MethodGet, path+"/reply", nil)))
		if unchanged.ID != automatic.ID || unchanged.Status != "approved" || !unchanged.BasisCurrent {
			t.Fatalf("acknowledgement invalidated approved text: %+v", unchanged)
		}
		record(path, "later-faq", "customer_reply", "底片怎么给？")
		record(path, "later-refund", "customer_reply", "可以申请退款吗？")
		runQueue()
		refund := readDraft(check(http.StatusOK, call(http.MethodGet, path+"/reply", nil)))
		if !refund.Automatic || refund.Route != "handoff" || refund.ID == automatic.ID || refund.InboundEventID <= automatic.InboundEventID ||
			strings.Contains(refund.Reply, "JPEG") {
			t.Fatalf("automatic draft failed to prioritize latest risky input: %+v", refund)
		}
		check(http.StatusConflict, call(http.MethodPost, path+"/reply/approve",
			replyReviewRequest{RequestKey: "no-automatic-refund", DraftID: refund.ID}))
		record(path, "after-refund", "customer_reply", "我想再问一下原片。")
		record(path, "stopped", "do_not_contact", "客户要求停止联系")
		runQueue()
		stopped := readDraft(check(http.StatusOK, call(http.MethodGet, path+"/reply", nil)))
		if stopped.ID != refund.ID {
			t.Fatal("background worker drafted for a customer that opted out")
		}
		var automaticCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM office_lead_events
			WHERE lead_id=$1 AND action='reply_drafted' AND payload->>'automatic'='true'`, receipt.ID).Scan(&automaticCount); err != nil ||
			automaticCount != 2 || calls.Load() != providerCalls {
			t.Fatalf("auto work was duplicated or called the model: drafts=%d calls=%d (%v)", automaticCount, calls.Load()-providerCalls, err)
		}
		explicit := createLead("known-customer-question", "原片怎么给？")
		ruleOnly := readDraft(check(http.StatusOK, call(http.MethodPost, explicit+"/reply", optedIn)))
		if !strings.Contains(ruleOnly.Reply, "JPEG") || ruleOnly.ModelIntent == nil || ruleOnly.ModelIntent.Status != "rule_only" || calls.Load() != providerCalls {
			t.Fatalf("clear FAQ unexpectedly needed the provider: %+v", ruleOnly)
		}
	})
}
