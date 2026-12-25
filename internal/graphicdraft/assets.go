package graphicdraft

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	_ "golang.org/x/image/webp"
)

const maxAssetBytes = 8 << 20

type asset struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	URL      string `json:"url"`
	Origin   string `json:"origin"`
}

func (a *asset) setSource() {
	a.URL = "/api/owner/graphic/assets/" + a.ID
	a.Origin = "owner"
}

func readAssets(ctx context.Context, q dbQueryer, ids []string) ([]asset, error) {
	if len(ids) == 0 {
		return []asset{}, nil
	}
	rows, err := q.Query(ctx, `SELECT a.id, a.filename, a.width, a.height
		FROM unnest($1::text[]) WITH ORDINALITY AS picked(id, position)
		JOIN desk_graphic_assets a ON a.id = picked.id ORDER BY picked.position`, ids)
	if err != nil {
		return nil, err
	}
	return scanAssets(rows)
}

func scanAssets(rows pgx.Rows) ([]asset, error) {
	defer rows.Close()
	assets := []asset{}
	for rows.Next() {
		var a asset
		if err := rows.Scan(&a.ID, &a.Filename, &a.Width, &a.Height); err != nil {
			return nil, err
		}
		a.setSource()
		assets = append(assets, a)
	}
	return assets, rows.Err()
}

func (s *Service) listAssets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT id, filename, width, height FROM desk_graphic_assets
		ORDER BY created_at DESC, id LIMIT 24`)
	if err != nil {
		unavailable(w, err)
		return
	}
	items, err := scanAssets(rows)
	if err != nil {
		unavailable(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, struct {
		Items []asset `json:"items"`
	}{Items: items})
}

func assetName(value string) string {
	value = path.Base(strings.ReplaceAll(value, `\`, `/`))
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, value))
	if value == "" || value == "." || value == "/" {
		return "上传的照片"
	}
	runes := []rune(value)
	return string(runes[:min(len(runes), 120)])
}

func readImageConfig(raw []byte) (image.Config, string, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return config, "", err
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 10000 || config.Height > 10000 ||
		int64(config.Width)*int64(config.Height) > 40_000_000 {
		return config, "", errors.New("image dimensions out of range")
	}
	switch format {
	case "jpeg", "png", "webp":
		return config, "image/" + format, nil
	default:
		return config, "", errors.New("unsupported image format")
	}
}

func (s *Service) upload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxAssetBytes+(16<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusBadRequest, "请选择要放进图文的照片。")
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		fail(w, http.StatusBadRequest, "请选择要放进图文的照片。")
		return
	}
	filename := assetName(part.FileName())
	raw, err := io.ReadAll(io.LimitReader(part, maxAssetBytes+1))
	var tooLarge *http.MaxBytesError
	if len(raw) > maxAssetBytes || errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "每张照片最多 8 MB。")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "照片没有传完整，请重新选择。")
		return
	}
	if _, err := reader.NextPart(); err != io.EOF {
		fail(w, http.StatusBadRequest, "请一次上传一张照片。")
		return
	}
	config, mime, err := readImageConfig(raw)
	if err != nil {
		fail(w, http.StatusBadRequest, "请选择可读取的 JPG、PNG 或 WebP 照片。")
		return
	}
	digest := sha256.Sum256(raw)
	a := asset{ID: hex.EncodeToString(digest[:]), Width: config.Width, Height: config.Height}
	if err := s.db.QueryRow(r.Context(), `INSERT INTO desk_graphic_assets (id, filename, media_type, width, height, data)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (id) DO UPDATE SET id=EXCLUDED.id RETURNING filename`,
		a.ID, filename, mime, a.Width, a.Height, raw).Scan(&a.Filename); err != nil {
		unavailable(w, err)
		return
	}
	a.setSource()
	jsonResponse(w, http.StatusCreated, a)
}

func (s *Service) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !assetID.MatchString(id) {
		fail(w, http.StatusNotFound, "没有找到这张照片。")
		return
	}
	var mime string
	var raw []byte
	err := s.db.QueryRow(r.Context(), `SELECT media_type, data FROM desk_graphic_assets WHERE id=$1`, id).Scan(&mime, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "没有找到这张照片。")
		return
	}
	if err != nil {
		unavailable(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(raw)
	}
}
