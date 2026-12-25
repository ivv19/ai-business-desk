package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPublicationTransitions(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	draft := Draft{Status: "draft", Copy: "小林的摄影须知"}
	future := now.Add(time.Hour)
	at := future.Format(time.RFC3339)
	if err := apply(&draft, action{Action: "schedule", ScheduledAt: at}, now); err == nil {
		t.Fatal("scheduled an unapproved draft")
	}
	if err := apply(&draft, action{Action: "approve"}, now); err != nil {
		t.Fatal(err)
	}
	if err := apply(&draft, action{Action: "schedule", ScheduledAt: at}, now); err != nil {
		t.Fatal(err)
	}
	if err := apply(&draft, action{Action: "approve", Copy: "替换已排期文案"}, now); err == nil {
		t.Fatal("replaced approved text while scheduled")
	}
	if got := publicationState(draft, now); got != "scheduled" {
		t.Fatal(got)
	}
	if got := publicationState(draft, future); got != "due" {
		t.Fatal(got)
	}
	if got := publicationState(draft, future.Add(24*time.Hour)); got != "overdue" {
		t.Fatal(got)
	}
	if err := apply(&draft, action{Action: "schedule", ScheduledAt: at}, future); err != nil {
		t.Fatal("failed to replay schedule", err)
	}
	if err := apply(&draft, action{Action: "publication_failed", Failure: "平台拒绝文件"}, future); err != nil {
		t.Fatal(err)
	}
	if got := publicationState(draft, future); got != "failed" {
		t.Fatal(got)
	}
	if err := apply(&draft, action{Action: "schedule", ScheduledAt: future.Add(time.Hour).Format(time.RFC3339)}, future); err != nil {
		t.Fatal(err)
	}
	if draft.PublicationFailure != "" {
		t.Fatal("rescheduling left a stale failure")
	}
	publish := action{Action: "publish", Link: "https://example.com/published"}
	if err := apply(&draft, publish, future); err != nil {
		t.Fatal(err)
	}
	if err := apply(&draft, publish, future.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if draft.Status != "published" || draft.PublishedAt == nil || !draft.PublishedAt.Equal(future) {
		t.Fatalf("publishing was not recorded idempotently: %+v", draft)
	}
	if err := apply(&draft, action{Action: "publication_failed", Failure: "已发布后又报错"}, future); err == nil {
		t.Fatal("reopened a published item")
	}
}

func TestPostgresContentCadence(t *testing.T) {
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
	schemaName := "studio_cadence_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	testSchema := pgx.Identifier{schemaName}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+testSchema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+testSchema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = testSchema
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "synthetic-owner" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	})
	request := func(method, path string, input any, want int, out any) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw)).WithContext(ctx)
		req.Header.Set("Authorization", "synthetic-owner")
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		if resp.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.Code, want, resp.Body)
		}
		if out != nil {
			if err := json.Unmarshal(resp.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const base = "/api/owner/content"
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, base+"/plans", nil))
	if r.Code != http.StatusUnauthorized {
		t.Fatalf("content plan routes require owner authentication, got HTTP %d", r.Code)
	}
	var template Draft
	request(http.MethodPost, base, Brief{
		Channel: "xiaohongshu", Title: "外景照预约须知", Topic: "选片", Audience: "个人写真客户",
		CustomerProfile: "第一次拍摄", Scene: "预约外景前", Proof: "使用已审核素材", CTA: "留言了解",
	}, http.StatusCreated, &template)
	now := time.Now().UTC().Truncate(time.Second)
	settings := struct {
		Enabled      bool   `json:"enabled"`
		TemplateID   string `json:"template_id"`
		IntervalDays int    `json:"interval_days"`
		NextRunAt    string `json:"next_run_at"`
	}{true, template.ID, 7, now.Format(time.RFC3339)}
	request(http.MethodPut, base+"/plans/douyin", settings, http.StatusBadRequest, nil)
	var plan cadence
	request(http.MethodPut, base+"/plans/xiaohongshu", settings, http.StatusOK, &plan)
	if plan.TemplateID != template.ID || plan.State != "due" {
		t.Fatalf("bad plan: %+v", plan)
	}

	var wg sync.WaitGroup
	counts := make(chan int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.runDueCadence(ctx, now)
			if err != nil {
				t.Error(err)
				return
			}
			counts <- len(result)
		}()
	}
	wg.Wait()
	close(counts)
	generated := 0
	for n := range counts {
		generated += n
	}
	if generated != 1 {
		t.Fatalf("concurrent jobs generated %d drafts", generated)
	}
	var plans []cadence
	request(http.MethodGet, base+"/plans", nil, http.StatusOK, &plans)
	if len(plans) != 1 || plans[0].State != "waiting_for_review" {
		t.Fatalf("expected a single pending draft: %+v", plans)
	}
	id := plans[0].LastDraftID
	var draft Draft
	request(http.MethodGet, base+"/"+id, nil, http.StatusOK, &draft)
	if draft.ID == template.ID || draft.Status != "draft" || draft.Channel != template.Channel {
		t.Fatalf("cadence bypassed approval or created another channel: %+v", draft)
	}
	actions := base + "/" + id + "/actions"
	at := now.Add(time.Hour).Format(time.RFC3339)
	request(http.MethodPost, actions, action{Action: "schedule", ScheduledAt: at}, http.StatusConflict, nil)
	request(http.MethodPost, actions, action{Action: "approve"}, http.StatusOK, nil)
	request(http.MethodPut, base+"/plans/xiaohongshu", settings, http.StatusOK, &plan)
	if plan.State != "waiting_for_schedule" {
		t.Fatalf("expected approved draft waiting for scheduling: %+v", plan)
	}
	var created []Draft
	request(http.MethodPost, base+"/plans/run", struct{}{}, http.StatusOK, &created)
	if len(created) != 0 {
		t.Fatal("created another draft while an item needed scheduling")
	}
	request(http.MethodPost, actions, action{Action: "schedule", ScheduledAt: at}, http.StatusOK, nil)
	request(http.MethodPost, actions, action{Action: "publication_failed", Failure: "合成平台故障"}, http.StatusOK, nil)
	var queue []publicationItem
	request(http.MethodGet, base+"/queue", nil, http.StatusOK, &queue)
	if len(queue) != 1 || queue[0].ID != id || queue[0].State != "failed" || queue[0].PublicationFailure != "合成平台故障" {
		t.Fatalf("expected a concrete failure to act on: %+v", queue)
	}
	request(http.MethodPost, actions, action{Action: "publish", Link: "https://example.com/photo"}, http.StatusOK, nil)
	request(http.MethodGet, base+"/queue", nil, http.StatusOK, &queue)
	if len(queue) != 0 {
		t.Fatal("published item remained in queue")
	}
	request(http.MethodPost, base+"/plans/run", struct{}{}, http.StatusOK, &created)
	if len(created) != 1 || created[0].Status != "draft" {
		t.Fatalf("expected another draft after manual publishing: %+v", created)
	}
	request(http.MethodPut, base+"/plans/xiaohongshu", map[string]bool{"enabled": false}, http.StatusOK, &plan)
	if plan.State != "disabled" || plan.TemplateID != template.ID {
		t.Fatalf("paused plan lost its settings or stayed active: %+v", plan)
	}
	restarted, err := New(ctx, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	plans, err = readCadences(ctx, restarted.db, "xiaohongshu", now)
	if err != nil || len(plans) != 1 || plans[0].Enabled || plans[0].LastDraftID != created[0].ID {
		t.Fatalf("plan did not persist after restart: %+v %v", plans, err)
	}
	t.Run("worker catches up on startup", func(t *testing.T) {
		brief := template.Brief
		brief.Channel = "douyin"
		var videoTemplate Draft
		request(http.MethodPost, base, brief, http.StatusCreated, &videoTemplate)
		settings.TemplateID = videoTemplate.ID
		settings.NextRunAt = now.Add(-14 * 24 * time.Hour).Format(time.RFC3339)
		request(http.MethodPut, base+"/plans/douyin", settings, http.StatusOK, nil)
		workerCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		done := make(chan struct{})
		go func() {
			restarted.RunCadence(workerCtx)
			close(done)
		}()
		defer func() {
			stop()
			<-done
		}()
		poll := time.NewTicker(10 * time.Millisecond)
		defer poll.Stop()
		for {
			select {
			case <-workerCtx.Done():
				t.Fatal("cadence worker did not process the overdue plan after starting")
			case <-poll.C:
			}
			active, err := readCadences(ctx, db, "douyin", now)
			if err != nil {
				t.Fatal(err)
			}
			if active[0].LastDraftID != "" {
				if active[0].State != "waiting_for_review" || !active[0].NextRunAt.Equal(now.Add(7*24*time.Hour)) {
					t.Fatalf("invalid cadence state after wake-up: %+v", active[0])
				}
				return
			}
		}
	})
	t.Run("reference analysis", func(t *testing.T) {
		verifyAnalysisAPI(t, request, template.Brief)
	})
	t.Run("two formats on the same channel", func(t *testing.T) {
		brief := template.Brief
		for format, wantShots := range map[string]int{graphicFormat: 0, videoFormat: 4} {
			brief.Format = format
			var item Draft
			request(http.MethodPost, base, brief, http.StatusCreated, &item)
			request(http.MethodGet, base+"/"+item.ID, nil, http.StatusOK, &item)
			if item.Channel != brief.Channel || item.Format != format || item.Status != "draft" || len(item.Shots) != wantShots {
				t.Fatalf("format or channel was not persisted: %+v", item)
			}
		}
		brief.Format = "unknown"
		request(http.MethodPost, base, brief, http.StatusBadRequest, nil)
	})
}
