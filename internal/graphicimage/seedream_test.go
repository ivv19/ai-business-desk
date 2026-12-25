package graphicimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func opaquePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func imageResult(payload []byte) string {
	return `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(payload) + `"}]}`
}

func TestSeedreamRequestsOnlyDecorativeBackground(t *testing.T) {
	art := opaquePNG(t, width, height)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v3/images/generations" ||
			r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected image request: %s %s", r.Method, r.URL.Path)
		}
		var fields map[string]any
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Errorf("decode generation request: %v", err)
		}
		for key, want := range map[string]any{
			"model": seedreamModel, "size": "900x1200", "output_format": "png",
			"background": "opaque", "response_format": "b64_json", "watermark": true,
		} {
			if fields[key] != want {
				t.Errorf("generation field %q = %v, want %v", key, fields[key], want)
			}
		}
		prompt, ok := fields["prompt"].(string)
		if len(fields) != 7 || !ok || !strings.Contains(prompt, palettes["margin"]) || !strings.Contains(prompt, styles["paper"]) {
			t.Error("request must contain only the selected background settings and allowlisted prompt")
		}
		_, _ = io.WriteString(w, imageResult(art))
	}))
	defer server.Close()
	client, err := New("fixture-key", server.URL+"/api/v3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Generate(context.Background(), "unknown", "paper"); !errors.Is(err, ErrInvalidInput) || calls.Load() != 0 {
		t.Fatalf("invalid choice reached image provider: %v, requests %d", err, calls.Load())
	}
	if _, err := client.Generate(context.Background(), "margin", "free form"); !errors.Is(err, ErrInvalidInput) || calls.Load() != 0 {
		t.Fatalf("free-form style reached image provider: %v, requests %d", err, calls.Load())
	}
	got, err := client.Generate(context.Background(), "margin", "paper")
	if err != nil || !bytes.Equal(got, art) || calls.Load() != 1 {
		t.Fatalf("invalid image result: %d bytes, %v, requests %d", len(got), err, calls.Load())
	}
}

func TestSeedreamRejectsInvalidBackgrounds(t *testing.T) {
	art := opaquePNG(t, width, height)
	var transparent bytes.Buffer
	if err := png.Encode(&transparent, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, response string }{
		{name: "wrong size", response: imageResult(opaquePNG(t, width-1, height))},
		{name: "truncated PNG", response: imageResult(art[:33])},
		{name: "PNG with trailing bytes", response: imageResult(append(append([]byte(nil), art...), 1))},
		{name: "transparent", response: imageResult(transparent.Bytes())},
		{name: "bad encoding", response: `{"data":[{"b64_json":"?"}]}`},
		{name: "multiple results", response: `{"data":[{"b64_json":"a"},{"b64_json":"a"}]}`},
		{name: "URL only", response: `{"data":[{"url":"https://example.invalid/result.png"}]}`},
		{name: "nested failure", response: `{"data":[{"error":{"code":"failed"}}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := decodeBackground(strings.NewReader(test.response)); !errors.Is(err, ErrInvalidOutput) {
				t.Fatalf("invalid response accepted: %v", err)
			}
		})
	}
}

func TestSeedreamDoesNotFollowRedirectOrExposeProviderBody(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = io.WriteString(w, "operator-only error detail")
	}))
	defer server.Close()
	client, err := New("fixture-key", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Generate(context.Background(), "guide", "light")
	if !errors.Is(err, ErrUnavailable) || redirected.Load() != 0 || strings.Contains(err.Error(), "operator-only") {
		t.Fatalf("unexpected redirect outcome: %v, destinations called: %d", err, redirected.Load())
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := client.Generate(ctx, "guide", "light"); !errors.Is(err, ErrTimedOut) {
		t.Fatalf("deadline failure = %v, want ErrTimedOut", err)
	}
}

func TestSeedreamProviderConfiguration(t *testing.T) {
	client, err := New("", "")
	if err != nil || client != nil {
		t.Fatal("an absent key should leave the feature unconfigured")
	}
	client, err = New("fixture-key", "")
	if err != nil || client.endpoint != "https://ark.cn-beijing.volces.com/api/v3/images/generations" {
		t.Fatalf("unexpected default configuration: %v", err)
	}
	for _, endpoint := range []string{
		"https://example.invalid/api/v3", "http://ark.cn-beijing.volces.com", "http://192.0.2.1:8080",
		"https://ark.cn-beijing.volces.com/non-image-endpoint", "http://127.0.0.1:8080?extra=value",
	} {
		if _, err := New("fixture-key", endpoint); err == nil {
			t.Errorf("unexpected provider accepted: %s", endpoint)
		}
	}
}
