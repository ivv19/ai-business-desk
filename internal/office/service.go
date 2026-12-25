package office

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type Service struct {
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	Audience    string    `json:"audience"`
	Deliverable string    `json:"deliverable"`
	Price       string    `json:"price"`
	Duration    int       `json:"duration"`
	Version     int       `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type serviceInput struct {
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	Audience    string `json:"audience"`
	Deliverable string `json:"deliverable"`
	Price       string `json:"price"`
	Duration    int    `json:"duration"`
}

func (a *App) Published(ctx context.Context) (*Service, error) {
	var service *Service
	err := a.pool.QueryRow(ctx, "SELECT published FROM office_services WHERE id").Scan(&service)
	return service, err
}

func (a *App) publicService(w http.ResponseWriter, r *http.Request) {
	service, err := a.Published(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	if service == nil {
		respondError(w, missing("当前没有开放的服务。"))
		return
	}
	writeJSON(w, http.StatusOK, service)
}

type serviceState struct {
	Draft     *Service `json:"draft"`
	Published *Service `json:"published"`
}

func (a *App) ownerService(w http.ResponseWriter, r *http.Request) {
	var state serviceState
	err := a.pool.QueryRow(r.Context(), "SELECT draft,published FROM office_services WHERE id").
		Scan(&state.Draft, &state.Published)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (a *App) serviceVersions(w http.ResponseWriter, r *http.Request) {
	offset, limit, err := pagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	rows, err := a.pool.Query(r.Context(), `SELECT body FROM office_service_versions
		ORDER BY version DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		respondError(w, err)
		return
	}
	defer rows.Close()
	versions := []Service{}
	for rows.Next() {
		var version Service
		if err := rows.Scan(&version); err != nil {
			respondError(w, err)
			return
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, versions)
}

func (a *App) saveService(w http.ResponseWriter, r *http.Request) {
	var req serviceInput
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	draft := Service{
		Title: strings.TrimSpace(req.Title), Summary: strings.TrimSpace(req.Summary),
		Audience: strings.TrimSpace(req.Audience), Deliverable: strings.TrimSpace(req.Deliverable),
		Price: strings.TrimSpace(req.Price), Duration: req.Duration, UpdatedAt: time.Now().UTC(),
	}
	if err := validateService(draft); err != nil {
		respondError(w, err)
		return
	}
	data, err := json.Marshal(draft)
	if err != nil {
		respondError(w, err)
		return
	}
	var state serviceState
	if err := a.pool.QueryRow(r.Context(), `UPDATE office_services SET draft=$1 WHERE id RETURNING draft,published`, data).
		Scan(&state.Draft, &state.Published); err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func validateService(draft Service) error {
	fields := []struct {
		value string
		limit int
	}{
		{draft.Title, 120}, {draft.Summary, 800}, {draft.Audience, 200},
		{draft.Deliverable, 400}, {draft.Price, 120},
	}
	for _, field := range fields {
		if strings.ContainsRune(field.value, 0) || field.value == "" || utf8.RuneCountInString(field.value) > field.limit {
			return badInput("请填写完整服务信息，并缩短超出长度的字段。")
		}
	}
	if draft.Duration < 5 || draft.Duration > 480 {
		return badInput("服务时长应为 5 到 480 分钟。")
	}
	return nil
}

func (a *App) publishService(w http.ResponseWriter, r *http.Request) {
	if err := a.publish(r.Context()); err != nil {
		respondError(w, err)
		return
	}
	a.ownerService(w, r)
}

func (a *App) unpublishService(w http.ResponseWriter, r *http.Request) {
	if _, err := a.pool.Exec(r.Context(), "UPDATE office_services SET published=NULL WHERE id"); err != nil {
		respondError(w, err)
		return
	}
	a.ownerService(w, r)
}

func (a *App) publish(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var version int
	var draft Service
	err = tx.QueryRow(ctx, "SELECT draft,next_version FROM office_services WHERE id FOR UPDATE").Scan(&draft, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("还没有服务草稿。")
	}
	if err != nil {
		return err
	}
	if err := validateService(draft); err != nil {
		return err
	}
	draft.Version = version
	draft.UpdatedAt = time.Now().UTC()
	body, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO office_service_versions(version,body) VALUES ($1,$2)", version, body); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE office_services SET draft=$1,published=$1,next_version=$2 WHERE id", body, version+1); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
