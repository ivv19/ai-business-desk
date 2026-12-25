package office

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"
	"pet-grooming-agent/internal/model"
)

type App struct {
	pool               *pgxpool.Pool
	password           [32]byte
	key                [32]byte
	replyModel         *model.Client
	replyModelRequests singleflight.Group
	wechat             *wechatBridge
}

func New(ctx context.Context, pool *pgxpool.Pool, password string) (*App, error) {
	if pool == nil || strings.TrimSpace(password) == "" {
		return nil, errors.New("database and owner password are required")
	}
	app := &App{pool: pool, password: sha256.Sum256([]byte(password))}
	if _, err := rand.Read(app.key[:]); err != nil {
		return nil, err
	}
	if err := app.migrate(ctx); err != nil {
		return nil, fmt.Errorf("office migration: %w", err)
	}
	if err := app.migrateFollowups(ctx); err != nil {
		return nil, fmt.Errorf("follow-up migration: %w", err)
	}
	if err := app.migrateWeChat(ctx); err != nil {
		return nil, fmt.Errorf("wechat migration: %w", err)
	}
	if err := app.migrateInbox(ctx); err != nil {
		return nil, fmt.Errorf("inbox migration: %w", err)
	}
	if err := app.migrateCustomerRecords(ctx); err != nil {
		return nil, fmt.Errorf("customer records migration: %w", err)
	}
	if err := app.migrateCalendar(ctx); err != nil {
		return nil, fmt.Errorf("calendar migration: %w", err)
	}
	return app, nil
}

func (a *App) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/owner/experience/conversation", a.RequireOwner(a.previewConversation))
	mux.HandleFunc("GET /api/owner/reply-usage", a.RequireOwner(a.replyUsage))
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("GET /api/session", a.RequireOwner(a.session))
	mux.HandleFunc("POST /api/logout", a.RequireOwner(a.logout))
	mux.HandleFunc("GET /api/service", a.publicService)
	mux.HandleFunc("GET /api/owner/service", a.RequireOwner(a.ownerService))
	mux.HandleFunc("GET /api/owner/service/versions", a.RequireOwner(a.serviceVersions))
	mux.HandleFunc("PUT /api/owner/service", a.RequireOwner(a.saveService))
	mux.HandleFunc("POST /api/owner/service/publish", a.RequireOwner(a.publishService))
	mux.HandleFunc("POST /api/owner/service/unpublish", a.RequireOwner(a.unpublishService))
	mux.HandleFunc("POST /api/leads", a.publicCreateLead)
	mux.HandleFunc("POST /api/owner/leads", a.RequireOwner(a.ownerCreateLead))
	mux.HandleFunc("GET /api/owner/leads", a.RequireOwner(a.listLeads))
	mux.HandleFunc("GET /api/owner/leads/summary", a.RequireOwner(a.summarizeLeads))
	mux.HandleFunc("GET /api/owner/leads/{id}", a.RequireOwner(a.getLead))
	mux.HandleFunc("POST /api/owner/leads/{id}/actions", a.RequireOwner(a.changeLead))
	mux.HandleFunc("GET /api/owner/leads/{id}/reply", a.RequireOwner(a.getReply))
	mux.HandleFunc("POST /api/owner/leads/{id}/reply", a.RequireOwner(a.generateReply))
	mux.HandleFunc("POST /api/owner/leads/{id}/reply/approve", a.RequireOwner(a.reviewReply("approve")))
	mux.HandleFunc("POST /api/owner/leads/{id}/reply/handoff", a.RequireOwner(a.reviewReply("handoff")))
	mux.HandleFunc("POST /api/owner/leads/{id}/followup-events", a.RequireOwner(a.recordFollowupEvent))
	mux.HandleFunc("GET /api/owner/followups", a.RequireOwner(a.listFollowups))
	mux.HandleFunc("GET /api/owner/followups/schedule", a.RequireOwner(a.getFollowupSchedule))
	mux.HandleFunc("PUT /api/owner/followups/schedule", a.RequireOwner(a.setFollowupSchedule))
	mux.HandleFunc("POST /api/owner/followups/scan", a.RequireOwner(a.scanFollowups))
	mux.HandleFunc("POST /api/owner/followups/{id}/dismiss", a.RequireOwner(a.resolveFollowup("dismissed")))
	mux.HandleFunc("POST /api/owner/followups/{id}/mark-sent", a.RequireOwner(a.resolveFollowup("sent_manually")))
	a.registerOutreach(mux)
	a.registerInbox(mux)
	a.registerCustomerRecords(mux)
	a.registerCalendar(mux)
	a.registerWeChat(mux)
}

type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func badInput(message string) error {
	return &apiError{http.StatusBadRequest, "invalid_input", message}
}

func conflict(code, message string) error {
	return &apiError{http.StatusConflict, code, message}
}

func missing(message string) error {
	return &apiError{http.StatusNotFound, "not_found", message}
}

func respondError(w http.ResponseWriter, err error) {
	var problem *apiError
	if !errors.As(err, &problem) {
		slog.Error("office operation failed", "error", err)
		problem = &apiError{http.StatusInternalServerError, "internal_error", "操作暂未完成，请稍后再试。"}
	}
	writeJSON(w, problem.status, map[string]string{"error": problem.message, "code": problem.code})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decode(w http.ResponseWriter, r *http.Request, value any) error {
	if !sameOrigin(r) {
		return &apiError{http.StatusForbidden, "origin_forbidden", "请求来源与当前站点不一致。"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return badInput("请求格式不正确，或字段不受支持。")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return badInput("请求应为一个 JSON 对象。")
	}
	return nil
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.User == nil && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == "" &&
		strings.EqualFold(parsed.Host, r.Host)
}

func randomID() (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return hex.EncodeToString(nonce), nil
}

func validKey(key string) bool {
	if len(key) < 1 || len(key) > 120 {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("-_.:", c)) {
			return false
		}
	}
	return true
}

func (a *App) once(ctx context.Context, scope, key string, input any, fn func(pgx.Tx) (int, any, error)) (int, []byte, error) {
	if !validKey(key) {
		return 0, nil, badInput("缺少有效的请求编号，请重试。")
	}
	params, err := json.Marshal(input)
	if err != nil {
		return 0, nil, err
	}
	fingerprint := sha256.Sum256(params)
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 928))", scope+":"+key)
	if err != nil {
		return 0, nil, err
	}
	var previous []byte
	var response []byte
	var status int
	err = tx.QueryRow(ctx, `SELECT fingerprint, status, body FROM office_receipts WHERE scope=$1 AND request_key=$2`, scope, key).
		Scan(&previous, &status, &response)
	switch {
	case err == nil:
		if !bytes.Equal(fingerprint[:], previous) {
			return 0, nil, conflict("idempotency_conflict", "这个请求编号已有不同内容。")
		}
	case errors.Is(err, pgx.ErrNoRows):
		resultStatus, result, err := fn(tx)
		if err != nil {
			return 0, nil, err
		}
		status = resultStatus
		response, err = json.Marshal(result)
		if err != nil {
			return 0, nil, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO office_receipts(scope, request_key, fingerprint, status, body)
			VALUES ($1,$2,$3,$4,$5)`, scope, key, fingerprint[:], status, response)
		if err != nil {
			return 0, nil, err
		}
	default:
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return status, response, nil
}

func replyReceipt(w http.ResponseWriter, status int, response []byte, err error) {
	if err != nil {
		respondError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(response)
}
