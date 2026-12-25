package graphicdraft

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"mime"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	maxExportBytes = 24 << 20
	maxExportPNG   = 6 << 20
	maxExportText  = 8 << 10
	exportPNG      = "image/png"
	exportZIP      = "application/zip"
)

func (s *Service) approvedExportVersion(w http.ResponseWriter, r *http.Request) (int64, plan, bool) {
	var layout plan
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 {
		fail(w, http.StatusNotFound, "没有找到这个版本。")
		return 0, layout, false
	}
	var data []byte
	var approved int64
	err = s.db.QueryRow(r.Context(), `SELECT data, approved_revision FROM desk_graphic_versions WHERE revision=$1`, revision).Scan(&data, &approved)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "没有找到这个版本。")
		return 0, layout, false
	}
	if err != nil {
		unavailable(w, err)
		return 0, layout, false
	}
	if approved != revision {
		fail(w, http.StatusConflict, "请先确认此版本，再下载样板。")
		return 0, layout, false
	}
	if err := json.Unmarshal(data, &layout); err != nil {
		unavailable(w, err)
		return 0, layout, false
	}
	return revision, layout, true
}

func exportPageCount(layout plan) int {
	if layout.Format == "" {
		return 2 // Plans predating page_count use the original two-page renderer.
	}
	return layout.PageCount
}

func (s *Service) getVersionExport(w http.ResponseWriter, r *http.Request) {
	revision, _, ok := s.approvedExportVersion(w, r)
	if !ok {
		return
	}
	var contentType string
	var data []byte
	err := s.db.QueryRow(r.Context(), `SELECT content_type, data FROM desk_graphic_exports WHERE revision=$1`, revision).Scan(&contentType, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "这一版还没有保存的下载文件。")
		return
	}
	if err != nil {
		unavailable(w, err)
		return
	}
	var extension string
	if contentType == exportPNG {
		extension = "png"
	} else {
		extension = "zip"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="graphic-revision-%d.%s"`, revision, extension))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (s *Service) saveVersionExport(w http.ResponseWriter, r *http.Request) {
	revision, layout, ok := s.approvedExportVersion(w, r)
	if !ok {
		return
	}
	pageCount := exportPageCount(layout)
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (pageCount == 1 && contentType != exportPNG) || (pageCount > 1 && contentType != exportZIP) || pageCount < 1 || pageCount > 4 {
		fail(w, http.StatusBadRequest, "下载文件格式与确认的样板不一致。")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxExportBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "样板下载文件太大。")
		return
	}
	if err != nil || !validExport(data, pageCount) {
		fail(w, http.StatusBadRequest, "下载文件不完整，请重新准备样板。")
		return
	}
	changed, err := s.db.Exec(r.Context(), `INSERT INTO desk_graphic_exports (revision,content_type,data)
		SELECT revision,$2,$3 FROM desk_graphic_versions WHERE revision=$1 AND approved_revision=revision
		ON CONFLICT (revision) DO NOTHING`, revision, contentType, data)
	if err != nil {
		unavailable(w, err)
		return
	}
	status := http.StatusCreated
	if changed.RowsAffected() == 0 {
		status = http.StatusOK
	}
	jsonResponse(w, status, struct {
		Stored bool `json:"stored"`
	}{Stored: true})
}

func validExport(raw []byte, pageCount int) bool {
	if pageCount == 1 {
		return validExportPNG(raw)
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(archive.File) < pageCount || len(archive.File) > pageCount+1 {
		return false
	}
	localOffset := 0
	for index, entry := range archive.File {
		if !entry.Mode().IsRegular() || entry.Method != zip.Store || entry.Flags&9 != 0 {
			// The browser previews the exact stored entries and never inflates external data.
			return false
		}
		name := "01-封面.png"
		if index > 0 {
			name = fmt.Sprintf("%02d-内页.png", index+1)
		}
		if index == pageCount {
			name = "发布文案.txt"
		}
		if entry.Name != name || !advanceLocalEntry(raw, &localOffset, entry) {
			return false
		}
		if index == pageCount {
			content, ok := readZipEntry(entry, maxExportText)
			if !ok || !utf8.Valid(content) || bytes.ContainsRune(content, 0) {
				return false
			}
			continue
		}
		content, ok := readZipEntry(entry, maxExportPNG)
		if !ok || !validExportPNG(content) {
			return false
		}
	}
	return len(raw)-localOffset >= 4 && binary.LittleEndian.Uint32(raw[localOffset:]) == 0x02014b50
}

func advanceLocalEntry(raw []byte, offset *int, entry *zip.File) bool {
	// ZIP browsers read local headers when previewing, while archive tools read the central directory.
	const headerSize = 30
	if len(raw)-*offset < headerSize {
		return false
	}
	header := raw[*offset : *offset+headerSize]
	order := binary.LittleEndian
	if order.Uint32(header) != 0x04034b50 || order.Uint16(header[6:]) != entry.Flags || order.Uint16(header[8:]) != entry.Method ||
		order.Uint32(header[14:]) != entry.CRC32 || uint64(order.Uint32(header[18:])) != entry.CompressedSize64 ||
		uint64(order.Uint32(header[22:])) != entry.UncompressedSize64 {
		return false
	}
	nameStart := *offset + headerSize
	nameEnd := nameStart + int(order.Uint16(header[26:]))
	dataStart := nameEnd + int(order.Uint16(header[28:]))
	if dataStart > len(raw) || uint64(len(raw)-dataStart) < entry.CompressedSize64 || string(raw[nameStart:nameEnd]) != entry.Name {
		return false
	}
	directoryDataStart, err := entry.DataOffset()
	if err != nil || directoryDataStart != int64(dataStart) {
		return false
	}
	*offset = dataStart + int(entry.CompressedSize64)
	return true
}

func readZipEntry(entry *zip.File, limit int) ([]byte, bool) {
	if entry.UncompressedSize64 > uint64(limit) || entry.CompressedSize64 != entry.UncompressedSize64 {
		return nil, false
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, false
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	return data, err == nil && len(data) <= limit && uint64(len(data)) == entry.UncompressedSize64
}

func validExportPNG(raw []byte) bool {
	if len(raw) > maxExportPNG {
		return false
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width != 900 || config.Height != 1200 {
		return false
	}
	reader := bytes.NewReader(raw)
	_, err = png.Decode(reader)
	return err == nil && reader.Len() == 0
}
