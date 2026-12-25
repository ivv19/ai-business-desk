// Package profile stores an owner's private business profile for the task guide.
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	db *pgxpool.Pool
}

type fields struct {
	Name             string   `json:"name"`
	Contact          string   `json:"contact"`
	Scenes           []string `json:"scenes"`
	SceneNotes       string   `json:"scene_notes"`
	Goal             string   `json:"goal"`
	Channel          string   `json:"channel"`
	ReplyStyle       string   `json:"reply_style"`
	CustomerTypes    []string `json:"customer_types"`
	AcquisitionStyle string   `json:"acquisition_style"`
}

type savedProfile struct {
	fields
	UpdatedAt time.Time `json:"updated_at"`
}

type response struct {
	Profile  *savedProfile `json:"profile"`
	Estimate string        `json:"estimate,omitempty"`
}

func New(ctx context.Context, pool *pgxpool.Pool) (*Service, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109452)"); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_owner_profile (
		singleton boolean PRIMARY KEY CHECK (singleton),
		data jsonb NOT NULL CHECK (jsonb_typeof(data) = 'object'),
		updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
	)`); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &Service{db: pool}, nil
}

func (s *Service) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/owner/profile", owner(s.get))
	mux.HandleFunc("PUT /api/owner/profile", owner(s.save))
}

func write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	write(w, status, map[string]string{"code": code, "error": message})
}

func unavailable(w http.ResponseWriter, err error) {
	slog.Error("owner profile storage unavailable", "error_type", fmt.Sprintf("%T", err))
	fail(w, http.StatusServiceUnavailable, "profile_unavailable", "暂时无法读取或保存个人信息，请稍后重试。")
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	var value savedProfile
	err := s.db.QueryRow(r.Context(), `SELECT data, updated_at FROM desk_owner_profile WHERE singleton`).
		Scan(&value.fields, &value.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		write(w, http.StatusOK, response{})
		return
	}
	if err != nil {
		unavailable(w, err)
		return
	}
	write(w, http.StatusOK, result(value))
}

func (s *Service) save(w http.ResponseWriter, r *http.Request) {
	var input fields
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "invalid_profile", "请核对个人信息和选项。")
		return
	}
	if message := input.normalize(); message != "" {
		fail(w, http.StatusBadRequest, "invalid_profile", message)
		return
	}
	value := savedProfile{fields: input}
	err := s.db.QueryRow(r.Context(), `INSERT INTO desk_owner_profile (singleton, data)
		VALUES (true, $1)
		ON CONFLICT (singleton) DO UPDATE SET data = EXCLUDED.data, updated_at = clock_timestamp()
		RETURNING updated_at`, input).Scan(&value.UpdatedAt)
	if err != nil {
		unavailable(w, err)
		return
	}
	write(w, http.StatusOK, result(value))
}

func (input *fields) normalize() string {
	input.Name = strings.TrimSpace(input.Name)
	input.Contact = strings.TrimSpace(input.Contact)
	input.SceneNotes = strings.TrimSpace(input.SceneNotes)
	if input.Name == "" || !validText(input.Name, 100, false) {
		return "请填写 100 字以内的姓名或网名。"
	}
	if !validText(input.Contact, 200, false) {
		return "请将联系方式控制在 200 字以内。"
	}
	if len(input.Scenes) == 0 || !uniqueOptions(input.Scenes,
		"photography", "creative", "retail", "local_service", "professional", "education", "business_service", "other") {
		return "请从业务场景中选择至少一项。"
	}
	if !validText(input.SceneNotes, 1500, true) {
		return "请将补充的业务场景控制在 1500 字以内。"
	}
	if input.Goal != "" && !slices.Contains([]string{"content", "reply", "acquisition"}, input.Goal) {
		return "请核对上次体验的任务。"
	}
	if input.Channel == "" {
		input.Channel = "undecided"
	}
	if !slices.Contains([]string{"douyin", "xiaohongshu", "wechat_video", "wechat", "qq", "web", "undecided"}, input.Channel) {
		return "请选择有效的体验渠道。"
	}
	if input.ReplyStyle != "" && !slices.Contains([]string{"warm", "concise", "professional"}, input.ReplyStyle) {
		return "请选择有效的回复风格。"
	}
	if !uniqueOptions(input.CustomerTypes, "individual", "family", "small_business", "company", "local", "existing") {
		return "请核对选择的客户类型。"
	}
	if input.AcquisitionStyle != "" && !slices.Contains([]string{"consultative", "case_example", "direct"}, input.AcquisitionStyle) {
		return "请选择有效的获客风格。"
	}
	if input.CustomerTypes == nil {
		input.CustomerTypes = []string{}
	}
	return ""
}

func validText(value string, max int, allowMultiline bool) bool {
	return utf8.RuneCountInString(value) <= max && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(allowMultiline && (r == '\n' || r == '\r' || r == '\t'))
	})
}

func uniqueOptions(selected []string, allowed ...string) bool {
	if len(selected) > len(allowed) {
		return false
	}
	seen := make(map[string]bool, len(selected))
	for _, value := range selected {
		if seen[value] || !slices.Contains(allowed, value) {
			return false
		}
		seen[value] = true
	}
	return true
}

func result(value savedProfile) response {
	value.UpdatedAt = value.UpdatedAt.UTC()
	estimate := ""
	switch value.Goal {
	case "content":
		estimate = "本次可生成内容初稿，发布时间在你审核后安排。"
	case "reply":
		estimate = "提交后可生成回复示例，资料需核对时会提示。"
	case "acquisition":
		estimate = "本次可预览获客思路，联系时间由你确认。"
	}
	return response{Profile: &value, Estimate: estimate}
}
