// Package graphicdraft stores a private, revisioned graphic draft and its owner-provided assets.
package graphicdraft

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	db *pgxpool.Pool
}

type plan struct {
	Brief        string   `json:"brief"`
	Goal         string   `json:"goal"`
	Template     string   `json:"template"`
	AssetIDs     []string `json:"asset_ids"`
	Title        string   `json:"title"`
	Subtitle     string   `json:"subtitle"`
	Caption      string   `json:"caption"`
	ReferenceID  string   `json:"reference_id"`
	BackgroundID string   `json:"background_id,omitempty"`
	Format       string   `json:"format,omitempty"`
	Recipe       string   `json:"recipe,omitempty"`
	Font         string   `json:"font,omitempty"`
	PageCount    int      `json:"page_count,omitempty"`
	Variant      int      `json:"variant,omitempty"`
	PageVariants []int    `json:"page_variants,omitempty"`
	CropFrames   []int    `json:"crop_frames,omitempty"`
	ArtDirection string   `json:"art_direction,omitempty"`
	FocalX       *int     `json:"focal_x,omitempty"`
	FocalY       *int     `json:"focal_y,omitempty"`
	LeadIndex    int      `json:"lead_index,omitempty"`
	ProtectMain  bool     `json:"protect_main,omitempty"`
}

type revisionInput struct {
	Revision *int64 `json:"revision"`
}

type saveInput struct {
	plan
	revisionInput
}

type draft struct {
	plan
	Revision         int64       `json:"revision"`
	ApprovedRevision int64       `json:"approved_revision"`
	Assets           []asset     `json:"assets"`
	Background       *background `json:"background,omitempty"`
}

type response struct {
	Draft *draft `json:"draft"`
}

var (
	referenceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,79}$`)
	assetID     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func New(ctx context.Context, pool *pgxpool.Pool) (*Service, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(602109461)`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_graphic_assets (
		id text PRIMARY KEY,
		filename text NOT NULL,
		media_type text NOT NULL,
		width integer NOT NULL,
		height integer NOT NULL,
		data bytea NOT NULL
	)`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE desk_graphic_assets
		ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE INDEX IF NOT EXISTS desk_graphic_assets_recent_idx
		ON desk_graphic_assets (created_at DESC, id)`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_graphic_backgrounds (
		id text PRIMARY KEY,
		style text NOT NULL,
		data bytea NOT NULL
	)`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_graphic_draft (
		singleton boolean PRIMARY KEY CHECK (singleton),
		data jsonb,
		revision bigint NOT NULL DEFAULT 0,
		approved_revision bigint NOT NULL DEFAULT 0,
		approved_hash text,
		CHECK (approved_revision = 0 OR approved_revision = revision)
	)`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO desk_graphic_draft (singleton) VALUES (true) ON CONFLICT DO NOTHING`); err != nil {
		return nil, err
	}
	if err := prepareVersionHistory(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &Service{db: pool}, nil
}

func (s *Service) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/owner/graphic/draft", owner(s.get))
	mux.HandleFunc("PUT /api/owner/graphic/draft", owner(s.save))
	mux.HandleFunc("POST /api/owner/graphic/approve", owner(s.approve))
	mux.HandleFunc("GET /api/owner/graphic/versions", owner(s.listVersions))
	mux.HandleFunc("GET /api/owner/graphic/versions/{revision}", owner(s.getVersion))
	mux.HandleFunc("GET /api/owner/graphic/versions/{revision}/export", owner(s.getVersionExport))
	mux.HandleFunc("PUT /api/owner/graphic/versions/{revision}/export", owner(s.saveVersionExport))
	mux.HandleFunc("GET /api/owner/graphic/assets", owner(s.listAssets))
	mux.HandleFunc("POST /api/owner/graphic/assets", owner(s.upload))
	mux.HandleFunc("GET /api/owner/graphic/assets/{id}", owner(s.download))
}

func jsonResponse(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(data)
}

func fail(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}

func unavailable(w http.ResponseWriter, err error) {
	slog.Error("graphic draft storage unavailable", "error", err)
	fail(w, http.StatusServiceUnavailable, "暂时无法读取或保存图文，请稍后重试。")
}

func decode(r *http.Request, w http.ResponseWriter, value any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10))
	d.DisallowUnknownFields()
	return d.Decode(value) == nil && d.Decode(new(any)) == io.EOF
}

func (p *plan) normalize() string {
	p.Brief = strings.TrimSpace(p.Brief)
	p.Title = strings.TrimSpace(p.Title)
	p.Subtitle = strings.TrimSpace(p.Subtitle)
	p.Caption = strings.TrimSpace(p.Caption)
	for _, field := range []struct {
		name      string
		value     string
		limit     int
		multiline bool
	}{
		{"创作要求", p.Brief, 500, true},
		{"标题", p.Title, 60, false},
		{"副标题", p.Subtitle, 120, false},
		{"正文", p.Caption, 1500, true},
	} {
		invalid := strings.ContainsFunc(field.value, func(r rune) bool {
			return unicode.IsControl(r) && !(field.multiline && (r == '\n' || r == '\r' || r == '\t'))
		})
		if invalid || utf8.RuneCountInString(field.value) > field.limit {
			return "请核对" + field.name + "的字数和格式。"
		}
	}
	if p.Goal == "" {
		p.Goal = "inquiry"
	}
	if p.Template == "" {
		p.Template = "full"
	}
	if !slices.Contains([]string{"inquiry", "visit", "save", "buy"}, p.Goal) || !validTemplate(p.Template) {
		return "请选择有效的图文目标和版式。"
	}
	if len(p.AssetIDs) > 4 {
		return "一篇图文最多使用 4 张照片。"
	}
	if p.AssetIDs == nil {
		p.AssetIDs = []string{}
	}
	seen := make(map[string]bool, len(p.AssetIDs))
	for _, id := range p.AssetIDs {
		if !assetID.MatchString(id) || seen[id] {
			return "请选择有效且不重复的照片。"
		}
		seen[id] = true
	}
	if p.ReferenceID != "" && !referenceID.MatchString(p.ReferenceID) {
		return "请重新选择参考。"
	}
	if p.BackgroundID != "" && (!assetID.MatchString(p.BackgroundID) || len(p.AssetIDs) == 0) {
		return "加上照片后，请重新选择背景。"
	}
	if !p.normalizeLayout() {
		return "请检查排版方式、字体和页数。"
	}
	if !p.validCoverArt() {
		return "请检查封面风格、主图和取景焦点。"
	}
	if len(p.CropFrames) != 0 && (p.Format == "" || p.Format == "strip" || len(p.CropFrames) != p.PageCount*4 ||
		slices.ContainsFunc(p.CropFrames, func(crop int) bool { return crop < 0 || crop > 5 })) {
		return "请检查各图片框的裁切方式。"
	}
	return ""
}

func (p *plan) normalizeLayout() bool {
	if p.Format == "" {
		return p.Recipe == "" && p.Font == "" && p.PageCount == 0 && p.Variant == 0 && len(p.PageVariants) == 0
	}
	if p.Recipe == "" {
		p.Recipe = "editorial"
	}
	if p.Font == "" {
		p.Font = "sans"
	}
	if !slices.Contains([]string{"editorial", "hero", "split", "diagonal", "contact", "detail", "strip-gallery", "stack", "asym", "postcard", "sequence", "story"}, p.Recipe) ||
		!slices.Contains([]string{"sans", "serif", "vertical", "arc"}, p.Font) || p.Variant < 0 || p.Variant > 10000 {
		return false
	}
	switch p.Format {
	case "cover", "collage":
		if p.PageCount == 0 {
			p.PageCount = 1
		}
		return p.PageCount == 1 && len(p.PageVariants) == 0
	case "strip":
		if p.PageCount == 0 {
			p.PageCount = 2
		}
		return p.PageCount >= 2 && p.PageCount <= 4 && len(p.PageVariants) == 0
	case "pages":
		if p.PageCount == 0 {
			p.PageCount = 2
		}
		if p.PageCount < 1 || p.PageCount > 4 || len(p.PageVariants) != 0 && len(p.PageVariants) != p.PageCount {
			return false
		}
		return !slices.ContainsFunc(p.PageVariants, func(variant int) bool { return variant < 0 || variant > 10000 })
	default:
		return false
	}
}

func (p *plan) validCoverArt() bool {
	if p.ArtDirection == "" {
		return p.FocalX == nil && p.FocalY == nil && p.LeadIndex == 0 && !p.ProtectMain
	}
	if p.Format == "" || p.Format == "strip" || !slices.Contains([]string{"photo", "story", "question"}, p.ArtDirection) ||
		p.LeadIndex < 0 || p.LeadIndex >= len(p.AssetIDs) {
		return false
	}
	if p.FocalX == nil || p.FocalY == nil {
		return p.FocalX == nil && p.FocalY == nil
	}
	return *p.FocalX >= 0 && *p.FocalX <= 100 && *p.FocalY >= 0 && *p.FocalY <= 100
}

type dbQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

const readDraftSQL = `SELECT data, revision, approved_revision FROM desk_graphic_draft WHERE singleton`

func readDraft(ctx context.Context, q dbQueryer, lock bool) (draft, error) {
	query := readDraftSQL
	if lock {
		query += " FOR UPDATE"
	}
	return readDraftRow(ctx, q, q.QueryRow(ctx, query))
}

func readDraftRow(ctx context.Context, q dbQueryer, row pgx.Row) (draft, error) {
	var d draft
	var raw []byte
	if err := row.Scan(&raw, &d.Revision, &d.ApprovedRevision); err != nil {
		return d, err
	}
	if d.Revision > 0 {
		if err := json.Unmarshal(raw, &d.plan); err != nil {
			return d, err
		}
		assets, err := readAssets(ctx, q, d.AssetIDs)
		if err != nil {
			return d, err
		}
		if len(assets) != len(d.AssetIDs) {
			return d, errors.New("graphic draft references a missing asset")
		}
		d.Assets = assets
		d.Background, err = readBackground(ctx, q, d.BackgroundID)
		if err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	d, err := readDraft(r.Context(), s.db, false)
	if err != nil {
		unavailable(w, err)
		return
	}
	if d.Revision == 0 {
		jsonResponse(w, http.StatusOK, response{})
		return
	}
	jsonResponse(w, http.StatusOK, response{Draft: &d})
}

func samePlan(a, b plan) bool {
	return a.Brief == b.Brief && a.Goal == b.Goal && a.Template == b.Template && slices.Equal(a.AssetIDs, b.AssetIDs) &&
		a.Title == b.Title && a.Subtitle == b.Subtitle && a.Caption == b.Caption && a.ReferenceID == b.ReferenceID &&
		a.BackgroundID == b.BackgroundID && a.Format == b.Format && a.Recipe == b.Recipe && a.Font == b.Font &&
		a.PageCount == b.PageCount && a.Variant == b.Variant && slices.Equal(a.PageVariants, b.PageVariants) &&
		slices.Equal(a.CropFrames, b.CropFrames) && a.ArtDirection == b.ArtDirection &&
		a.LeadIndex == b.LeadIndex && a.ProtectMain == b.ProtectMain &&
		sameCoordinate(a.FocalX, b.FocalX) && sameCoordinate(a.FocalY, b.FocalY)
}

func sameCoordinate(a, b *int) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *Service) save(w http.ResponseWriter, r *http.Request) {
	var in saveInput
	if !decode(r, w, &in) || in.Revision == nil || *in.Revision < 0 {
		fail(w, http.StatusBadRequest, "请确认图文内容和草稿版本。")
		return
	}
	if invalid := in.plan.normalize(); invalid != "" {
		fail(w, http.StatusBadRequest, invalid)
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		unavailable(w, err)
		return
	}
	defer tx.Rollback(ctx)
	d, err := readDraft(ctx, tx, true)
	if err != nil {
		unavailable(w, err)
		return
	}
	if d.Revision != *in.Revision {
		fail(w, http.StatusConflict, "图文已有新版，请刷新查看后再保存。")
		return
	}
	if d.Revision == 0 || !samePlan(d.plan, in.plan) {
		assets, err := readAssets(ctx, tx, in.AssetIDs)
		if err != nil {
			unavailable(w, err)
			return
		}
		if len(assets) != len(in.AssetIDs) {
			fail(w, http.StatusBadRequest, "有照片尚未上传成功，请重新选择。")
			return
		}
		bg, err := readBackground(ctx, tx, in.BackgroundID)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, http.StatusBadRequest, "找不到这个背景，请重新选择。")
			return
		}
		if err != nil {
			unavailable(w, err)
			return
		}
		if err := snapshotCurrentDraft(ctx, tx); err != nil {
			unavailable(w, err)
			return
		}
		d = draft{plan: in.plan, Revision: d.Revision + 1, Assets: assets, Background: bg}
		if _, err := tx.Exec(ctx, `UPDATE desk_graphic_draft SET data=$1, revision=$2,
			approved_revision=0, approved_hash=NULL WHERE singleton`, d.plan, d.Revision); err != nil {
			unavailable(w, err)
			return
		}
		if err := snapshotCurrentDraft(ctx, tx); err != nil {
			unavailable(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		unavailable(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, response{Draft: &d})
}

func (s *Service) approve(w http.ResponseWriter, r *http.Request) {
	var in revisionInput
	if !decode(r, w, &in) || in.Revision == nil || *in.Revision <= 0 {
		fail(w, http.StatusBadRequest, "请先保存图文样板。")
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		unavailable(w, err)
		return
	}
	defer tx.Rollback(ctx)
	d, err := readDraft(ctx, tx, true)
	if err != nil {
		unavailable(w, err)
		return
	}
	if d.Revision != *in.Revision {
		fail(w, http.StatusConflict, "待审核的样板已经更新，请打开新版确认。")
		return
	}
	if d.Title == "" || len(d.Assets) == 0 {
		fail(w, http.StatusBadRequest, "请先填写标题并添加至少一张照片。")
		return
	}
	if d.ApprovedRevision != d.Revision {
		// Asset IDs are immutable byte hashes, so this digest also covers each source photo.
		planJSON, err := json.Marshal(d.plan)
		if err != nil {
			unavailable(w, err)
			return
		}
		digest := sha256.Sum256(planJSON)
		if _, err := tx.Exec(ctx, `UPDATE desk_graphic_draft SET approved_revision=$1, approved_hash=$2
			WHERE singleton`, d.Revision, hex.EncodeToString(digest[:])); err != nil {
			unavailable(w, err)
			return
		}
		d.ApprovedRevision = d.Revision
		if err := snapshotCurrentDraft(ctx, tx); err != nil {
			unavailable(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		unavailable(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, response{Draft: &d})
}
