package graphicdraft

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/png"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
)

const backgroundsPath = "/api/owner/graphic/backgrounds"

// BackgroundGenerator produces an independent PNG layer from two preset choices.
type BackgroundGenerator interface {
	Generate(context.Context, string, string) ([]byte, error)
}

type background struct {
	ID    string `json:"id"`
	Style string `json:"style"`
	URL   string `json:"url"`
}

func validTemplate(template string) bool {
	return slices.Contains([]string{"full", "margin", "detail", "sequence", "compare", "guide"}, template)
}

func readBackground(ctx context.Context, q dbQueryer, id string) (*background, error) {
	if id == "" {
		return nil, nil
	}
	result := &background{ID: id, URL: backgroundsPath + "/" + id}
	if err := q.QueryRow(ctx, `SELECT style FROM desk_graphic_backgrounds WHERE id=$1`, id).Scan(&result.Style); err != nil {
		return nil, err
	}
	return result, nil
}

// RegisterBackgrounds exposes optional generation independently of draft editing.
func (s *Service) RegisterBackgrounds(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc, provider BackgroundGenerator) {
	mux.HandleFunc("GET "+backgroundsPath+"/capability", owner(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, http.StatusOK, struct {
			Available bool `json:"available"`
		}{Available: provider != nil})
	}))
	mux.HandleFunc("POST "+backgroundsPath, owner(s.generateBackground(provider)))
	mux.HandleFunc("GET "+backgroundsPath+"/{id}", owner(s.downloadBackground))
}

func (s *Service) generateBackground(provider BackgroundGenerator) http.HandlerFunc {
	active := make(chan struct{}, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		if provider == nil {
			fail(w, http.StatusServiceUnavailable, "AI 背景暂未开通，可以继续使用原图样板。")
			return
		}
		var in struct {
			Template string `json:"template"`
			Style    string `json:"style"`
		}
		if !decode(r, w, &in) || !validTemplate(in.Template) || !slices.Contains([]string{"paper", "light", "solid"}, in.Style) {
			fail(w, http.StatusBadRequest, "请选择一个可用的版式和背景风格。")
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			fail(w, http.StatusConflict, "另一个背景正在生成，稍后再试。")
			return
		}
		raw, err := provider.Generate(r.Context(), in.Template, in.Style)
		if err != nil || !validBackground(raw) {
			fail(w, http.StatusBadGateway, "这次没有生成可用背景。可以继续排版，或稍后再试。")
			return
		}
		digest := sha256.Sum256(raw)
		id := hex.EncodeToString(digest[:])
		result := background{ID: id, URL: backgroundsPath + "/" + id}
		err = s.db.QueryRow(r.Context(), `INSERT INTO desk_graphic_backgrounds (id, style, data) VALUES ($1,$2,$3)
			ON CONFLICT (id) DO UPDATE SET id=EXCLUDED.id RETURNING style`, id, in.Style, raw).Scan(&result.Style)
		if err != nil {
			unavailable(w, err)
			return
		}
		jsonResponse(w, http.StatusCreated, result)
	}
}

func validBackground(raw []byte) bool {
	if len(raw) > maxAssetBytes {
		return false
	}
	source := bytes.NewReader(raw)
	config, err := png.DecodeConfig(source)
	if err != nil || config.Width != 900 || config.Height != 1200 {
		return false
	}
	source.Reset(raw)
	_, err = png.Decode(source)
	return err == nil
}

func (s *Service) downloadBackground(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !assetID.MatchString(id) {
		fail(w, http.StatusNotFound, "没有找到这个背景。")
		return
	}
	var raw []byte
	err := s.db.QueryRow(r.Context(), `SELECT data FROM desk_graphic_backgrounds WHERE id=$1`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "没有找到这个背景。")
		return
	}
	if err != nil {
		unavailable(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(raw)
	}
}
