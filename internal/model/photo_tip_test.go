package model

import (
	"context"
	"errors"
	"testing"
)

func TestPhotoTipEvidenceAndLocalGate(t *testing.T) {
	const q = "我拍照想要自然光"
	good := `{"intent":"photo_outcome","evidence":"自然光","suggestion":"可以在窗边拍。"}`
	if topic, tip, err := parseTip(good, q); err != nil || topic != IntentPhotoOutcome || tip != "可以在窗边拍。" {
		t.Fatal(topic, tip, err)
	}
	for _, raw := range []string{
		`{"intent":"photo_outcome","evidence":"人像","suggestion":"可以在窗边拍。"}`,
		`{"intent":"photo_outcome","evidence":"自然光","suggestion":"可以在窗边拍。","action":"book"}`,
		`{"intent":"book","evidence":"自然光","suggestion":"已订。"}`,
		`{"intent":"photo_outcome","evidence":"自然光","suggestion":null}`,
	} {
		if _, _, err := parseTip(raw, q); !errors.Is(err, ErrInvalidOutput) {
			t.Fatal(raw)
		}
	}
	c, err := New(Config{BaseURL: "https://example.test/v1", APIKey: "fixture", Model: "example"})
	if err != nil || c.LocalPhotoEnabled() {
		t.Fatal(err)
	}
	if _, _, err := c.PhotoTip(context.Background(), q, ""); !errors.Is(err, ErrDisabled) {
		t.Fatal("remote tip not disabled")
	}
	if _, err := New(Config{BaseURL: "http://host.docker.internal:11434/v1", Model: "fixture", APIKey: "not-allowed"}); err == nil {
		t.Fatal("credentials accepted")
	}
}
