package studio

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func verifyAnalysisAPI(t *testing.T, request func(string, string, any, int, any), brief Brief) {
	t.Helper()
	const base = "/api/owner/content/analyses"
	input := analysisInput{
		Title: "外景案例", SourceURL: "https://example.com/reference",
		Evidence: "客户原话，仅用于分析，不应出现在成稿中。",
		Hook:     "前 3 秒放一张备拍清单", Structure: "给两个准备步骤", CTA: "留言问档期",
	}
	request(http.MethodPost, base, input, http.StatusBadRequest, nil)
	input.Authorized = true
	var item contentAnalysis
	request(http.MethodPost, base, input, http.StatusCreated, &item)
	if len(item.Observations) < 4 || len(item.Hypotheses) != 2 ||
		!strings.Contains(item.Observations[0], input.Evidence) || item.Video != nil {
		t.Fatalf("analysis missing evidence or unsupported observation: %+v", item)
	}
	var all []contentAnalysis
	request(http.MethodGet, base, nil, http.StatusOK, &all)
	if len(all) != 1 || all[0].ID != item.ID || all[0].SourceURL != input.SourceURL {
		t.Fatalf("reference not in list: %+v", all)
	}
	request(http.MethodPost, base+"/not-found/draft", brief, http.StatusNotFound, nil)
	var draft Draft
	request(http.MethodPost, base+"/"+item.ID+"/draft", brief, http.StatusCreated, &draft)
	if draft.Status != "draft" || draft.AnalysisID != item.ID ||
		!strings.Contains(draft.Hypothesis, item.Hypotheses[0].Comparison) ||
		strings.Contains(draft.Copy, input.Evidence) || strings.Contains(draft.Copy, input.Hook) {
		t.Fatalf("expected unapproved draft with source analysis linkage and its own copy: %+v", draft)
	}
}

func TestReferenceVideoMetadata(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "reference.mp4")
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-f", "lavfi", "-i", "color=c=blue:s=320x240:r=12",
		"-t", "1", "-c:v", "mpeg4", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build local fixture: %v: %s", err, output)
	}
	result, err := inspectVideo(ctx, ffprobe, path)
	if err != nil {
		t.Fatal(err)
	}
	if result.DurationSeconds != 1 || result.Width != 320 || result.Height != 240 {
		t.Fatalf("unexpected local video parameters: %+v", result)
	}
	source, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	var payload bytes.Buffer
	form := multipart.NewWriter(&payload)
	for name, value := range map[string]string{
		"title": "Windows 参考视频", "evidence": "经营者核实的开场与结尾", "authorized": "on",
	} {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("video", "reference.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(part, source); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/owner/content/analyses", &payload)
	request.Header.Set("Content-Type", form.FormDataContentType())
	input, metadata, err := (&Studio{}).readAnalysisForm(httptest.NewRecorder(), request)
	if err != nil || input.Title != "Windows 参考视频" || metadata == nil || *metadata != *result {
		t.Fatalf("local multipart upload lost video or supplied evidence: %+v %+v %v", input, metadata, err)
	}
}
