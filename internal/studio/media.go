package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Renderer produces assets from the current draft without an external provider.
type Renderer struct {
	ffmpeg  string
	font    string
	workers chan struct{}
}

func NewRenderer(ffmpeg, font string) *Renderer {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	bin, err := exec.LookPath(ffmpeg)
	if err != nil {
		return nil
	}
	if font == "" {
		if runtime.GOOS == "windows" {
			font = filepath.Join(os.Getenv("WINDIR"), "Fonts", "msyh.ttc")
		} else {
			font = "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"
		}
	}
	absolute, err := filepath.Abs(font)
	if err != nil {
		return nil
	}
	if file, err := os.Stat(absolute); err != nil || !file.Mode().IsRegular() {
		return nil
	}
	return &Renderer{ffmpeg: bin, font: absolute, workers: make(chan struct{}, 2)}
}

func copyFont(source, dest string) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	closeErr := out.Close()
	return errors.Join(err, closeErr)
}

func wrapBlock(value string, cols, rows int) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	lines := make([]string, 0, rows)
	for len(runes) > 0 && len(lines) < rows {
		count := min(cols, len(runes))
		line := string(runes[:count])
		runes = runes[count:]
		if len(lines) == rows-1 && len(runes) > 0 {
			line = string([]rune(line)[:count-1]) + "…"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func textLayer(file string, y, size int, color string) string {
	return fmt.Sprintf("drawtext=fontfile=font.ttc:textfile=%s:expansion=none:fontcolor=%s:fontsize=%d:line_spacing=13:x=64:y=%d", file, color, size, y)
}

func (m *Renderer) render(ctx context.Context, dir, kind string, d Draft) (string, error) {
	if err := copyFont(m.font, filepath.Join(dir, "font.ttc")); err != nil {
		return "", err
	}
	write := func(name, text string, cols, rows int) error {
		return os.WriteFile(filepath.Join(dir, name), []byte(wrapBlock(text, cols, rows)), 0600)
	}
	if err := write("title.txt", d.Title, 12, 4); err != nil {
		return "", err
	}
	if err := write("badge.txt", "经营助手 · 模板示例", 21, 1); err != nil {
		return "", err
	}
	base := []string{
		"drawbox=x=32:y=32:w=656:h=1216:color=0xffffff:t=fill",
		"drawbox=x=64:y=194:w=100:h=8:color=0x375b9f:t=fill",
		textLayer("badge.txt", 100, 28, "0x375b9f"),
		textLayer("title.txt", 260, 46, "0x142246"),
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", "color=c=0xe7effa:s=720x1280:r=12"}
	name := "cover.png"
	if kind == "cover" {
		if err := write("body.txt", d.Topic, 16, 5); err != nil {
			return "", err
		}
		base = append(base, textLayer("body.txt", 675, 34, "0x2b4168"))
		args = append(args, "-vf", strings.Join(base, ","), "-frames:v", "1", "-threads", "1", name)
	} else {
		segments := []struct {
			text       string
			start, end int
		}{{d.Scene, 0, 4}, {d.CustomerProfile, 4, 12}, {d.Proof, 12, 23}, {d.CTA, 23, 30}}
		for i, segment := range segments {
			file := "slide" + strconv.Itoa(i) + ".txt"
			if err := write(file, segment.text, 16, 6); err != nil {
				return "", err
			}
			base = append(base, fmt.Sprintf("%s:enable='gte(t,%d)*lt(t,%d)'", textLayer(file, 675, 36, "0x2b4168"), segment.start, segment.end))
		}
		name = "storyboard.mp4"
		args = append(args, "-vf", strings.Join(base, ","), "-t", "30", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "25", "-threads", "2", "-pix_fmt", "yuv420p", "-movflags", "+faststart", name)
	}
	cmd := exec.CommandContext(ctx, m.ffmpeg, args...)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("ffmpeg: %w: %s", err, b)
	}
	return filepath.Join(dir, name), nil
}

func (s *Studio) export(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if kind != "cover" && kind != "video" {
		fail(w, 404, "未找到素材类型")
		return
	}
	if s.media == nil {
		fail(w, 503, "本地素材导出需要 FFmpeg 与中文字体")
		return
	}
	d, err := scan(s.db.QueryRow(r.Context(), "select data from desk_content where id=$1", r.PathValue("id")))
	if err != nil {
		fail(w, 404, "未找到内容")
		return
	}
	if d.Format == graphicFormat && kind == "video" {
		fail(w, http.StatusConflict, "图文草稿可导出封面 PNG。请生成短视频草稿以查看视频分镜。")
		return
	}
	select {
	case s.media.workers <- struct{}{}:
		defer func() { <-s.media.workers }()
	default:
		fail(w, 429, "正在生成其他素材，请稍后重试")
		return
	}
	dir, err := os.MkdirTemp("", "desk-render-*")
	if err != nil {
		fail(w, 500, "素材暂时无法导出")
		return
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	file, err := s.media.render(ctx, dir, kind, d)
	if err != nil {
		fail(w, 500, "素材生成失败，请核对 FFmpeg 的 drawtext 与 libx264 支持")
		return
	}
	content, err := os.Open(file)
	if err != nil {
		fail(w, 500, "无法打开生成素材")
		return
	}
	defer content.Close()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(file)+`"`)
	if kind == "cover" {
		w.Header().Set("Content-Type", "image/png")
	} else {
		w.Header().Set("Content-Type", "video/mp4")
	}
	http.ServeContent(w, r, filepath.Base(file), time.Time{}, content)
}
