package studio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxAnalysisVideo = 30 << 20

type videoMetadata struct {
	DurationSeconds float64 `json:"duration_seconds"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
}

func (s *Studio) probePath() (string, error) {
	if s.media != nil {
		if sibling, err := exec.LookPath(filepath.Join(filepath.Dir(s.media.ffmpeg), "ffprobe")); err == nil {
			return sibling, nil
		}
	}
	return exec.LookPath("ffprobe")
}

func (s *Studio) probeAnalysisVideo(ctx context.Context, file *multipart.FileHeader) (*videoMetadata, error) {
	extension := strings.ToLower(filepath.Ext(file.Filename))
	switch extension {
	case ".mp4", ".mov", ".mkv", ".webm":
	default:
		return nil, errors.New("参考视频支持 MP4、MOV、MKV、WebM")
	}
	if file.Size == 0 || file.Size > maxAnalysisVideo {
		return nil, errors.New("请上传可读取的视频，文件最多 30 MiB")
	}
	probe, err := s.probePath()
	if err != nil {
		return nil, errors.New("本机尚未找到 ffprobe，可以移除视频并提交已核实的文字记录")
	}
	source, err := file.Open()
	if err != nil {
		return nil, errors.New("无法读取参考视频")
	}
	defer source.Close()
	output, err := os.CreateTemp("", "desk-reference-*"+extension)
	if err != nil {
		return nil, errors.New("暂时无法读取参考视频")
	}
	defer os.Remove(output.Name())
	written, copyErr := io.Copy(output, io.LimitReader(source, maxAnalysisVideo+1))
	if err := errors.Join(copyErr, output.Close()); err != nil || written > maxAnalysisVideo {
		return nil, errors.New("暂时无法读取参考视频")
	}
	return inspectVideo(ctx, probe, output.Name())
}

func inspectVideo(ctx context.Context, probe, filename string) (*videoMetadata, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, probe, "-v", "error", "-protocol_whitelist", "file",
		"-format_whitelist", "mov,matroska,webm", "-probesize", "2000000", "-analyzeduration", "1500000",
		"-select_streams", "V:0", "-show_entries", "stream=width,height:format=duration",
		"-of", "json", filename).Output()
	if err != nil {
		return nil, errors.New("无法读取视频参数，请检查文件或仅使用文字记录")
	}
	var result struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(data, &result) != nil || len(result.Streams) != 1 {
		return nil, errors.New("参考文件中没有可读取的视频轨")
	}
	duration, err := strconv.ParseFloat(result.Format.Duration, 64)
	stream := result.Streams[0]
	if err != nil || math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 ||
		stream.Width <= 0 || stream.Height <= 0 {
		return nil, errors.New("视频的时间或画面尺寸无法确认")
	}
	return &videoMetadata{DurationSeconds: duration, Width: stream.Width, Height: stream.Height}, nil
}
