package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const inquiryExample = "我想拍外景写真，周六下午三点有空吗？大概多少钱？"
const resultExample = `{"topics":[{"intent":"availability","evidence":"有空吗"},{"intent":"price","evidence":"大概多少钱"}],"service":"外景写真","requested_date":"周六","requested_time":"下午三点"}`
const unknownResult = `{"topics":[{"intent":"unknown","evidence":""}],"service":null,"requested_date":null,"requested_time":null}`

func writeChoice(w http.ResponseWriter, content, refusal, finish string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": "fixture-model",
		"choices": []any{map[string]any{
			"finish_reason": finish,
			"message": map[string]any{
				"role": "assistant", "content": content, "refusal": refusal,
			},
		}},
	})
}

func newTestClient(t *testing.T, server *httptest.Server, timeout time.Duration) *Client {
	t.Helper()
	client, err := New(Config{BaseURL: server.URL + "/v1", APIKey: "fixture-key", Model: "fixture-model", Timeout: timeout})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func TestExtractRequestsStrictStructuredOutput(t *testing.T) {
	requests := make(chan map[string]json.RawMessage, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Errorf("unexpected request path, method, or authorization")
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request format: %v", err)
		}
		requests <- body
		writeChoice(w, resultExample, "", "stop")
	}))
	defer server.Close()
	client := newTestClient(t, server, 0)
	result, err := client.Extract(context.Background(), inquiryExample)
	if err != nil || !result.Has(IntentPrice) || !result.Has(IntentAvailability) || len(result.Topics) != 2 ||
		result.Service == nil || *result.Service != "外景写真" || result.RequestedDate == nil || *result.RequestedDate != "周六" ||
		result.RequestedTime == nil || *result.RequestedTime != "下午三点" {
		t.Fatalf("Extract = %#v, %v", result, err)
	}
	body := <-requests
	var messages []message
	if err := json.Unmarshal(body["messages"], &messages); err != nil || len(messages) != 2 ||
		messages[0].Role != "system" || messages[1] != (message{Role: "user", Content: inquiryExample}) {
		t.Fatalf("unexpected messages: %v", err)
	}
	var format struct {
		Type   string `json:"type"`
		Schema struct {
			Strict bool `json:"strict"`
			Schema struct {
				Required             []string `json:"required"`
				AdditionalProperties *bool    `json:"additionalProperties"`
			} `json:"schema"`
		} `json:"json_schema"`
	}
	if err := json.Unmarshal(body["response_format"], &format); err != nil || format.Type != "json_schema" || !format.Schema.Strict ||
		format.Schema.Schema.AdditionalProperties == nil || *format.Schema.Schema.AdditionalProperties || len(format.Schema.Schema.Required) != 4 {
		t.Fatalf("did not request closed strict output: %v", err)
	}
	if body["tools"] != nil || string(body["store"]) != "false" || string(body["max_completion_tokens"]) != "512" {
		t.Fatal("unexpected execution, storage, or generation privileges")
	}
}

func TestExtractFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name   string
		write  func(http.ResponseWriter)
		target error
		code   string
	}{
		{"unknown", func(w http.ResponseWriter) { writeChoice(w, unknownResult, "", "stop") }, ErrUnknown, "unknown"},
		{"refusal", func(w http.ResponseWriter) { writeChoice(w, "", "provider refusal", "stop") }, ErrRefused, "refused"},
		{"filter", func(w http.ResponseWriter) { writeChoice(w, "", "", "content_filter") }, ErrRefused, "refused"},
		{"truncated", func(w http.ResponseWriter) { writeChoice(w, resultExample, "", "length") }, ErrInvalidOutput, "invalid_output"},
		{"multiple choices", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"choices":[{},{}]}`) }, ErrInvalidOutput, "invalid_output"},
		{"oversize", func(w http.ResponseWriter) { _, _ = io.WriteString(w, strings.Repeat(" ", maxResponseBytes+1)) }, ErrInvalidOutput, "invalid_output"},
		{"upstream failure", func(w http.ResponseWriter) { http.Error(w, "sensitive provider details", 429) }, ErrUnavailable, "unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { test.write(w) }))
			defer server.Close()
			result, err := newTestClient(t, server, 0).Extract(context.Background(), inquiryExample)
			if !errors.Is(err, test.target) || Failure(err) != test.code || len(result.Topics) != 0 || strings.Contains(err.Error(), "sensitive provider details") {
				t.Fatalf("Extract = %#v, %v (%s)", result, err, Failure(err))
			}
		})
	}
}

func TestExtractTimesOutAndDoesNotFollowRedirects(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flush bool
	}{
		{"headers", false}, {"body", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.flush {
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-time.After(500 * time.Millisecond):
				}
			}))
			defer server.Close()
			_, err := newTestClient(t, server, 50*time.Millisecond).Extract(context.Background(), inquiryExample)
			if !errors.Is(err, ErrTimeout) || Failure(err) != "timeout" {
				t.Fatalf("expected timeout, got %v", err)
			}
		})
	}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("redirect was followed")
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	if _, err := newTestClient(t, server, 0).Extract(context.Background(), inquiryExample); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected unavailable on redirect, got %v", err)
	}
}

func TestConfigurationAndLocalInputValidation(t *testing.T) {
	client, err := New(Config{})
	if client != nil || err != nil {
		t.Fatal("empty config should leave model disabled")
	}
	if _, err := client.Extract(context.Background(), inquiryExample); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	for _, bad := range []Config{
		{Model: "fixture", BaseURL: "http://example.com", APIKey: "abc"},
		{Model: "fixture", BaseURL: "https://example.com"},
		{Model: "fixture", BaseURL: "https://name:secret@example.com", APIKey: "abc"},
		{Model: "fixture", BaseURL: "https://example.com?q=x", APIKey: "abc"},
		{Model: "fixture", BaseURL: "https://example.com#secret", APIKey: "abc"},
		{Model: "fixture", APIKey: "abc", Timeout: 11 * time.Second},
		{Model: "fixture\nmodel", APIKey: "abc"},
		{APIKey: "abc"},
	} {
		if client, err := New(bad); err == nil || client != nil {
			t.Fatal("invalid provider configuration accepted")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent an invalid excerpt")
	}))
	defer server.Close()
	client = newTestClient(t, server, 0)
	for _, value := range []string{"", " \n\t", "a\x00b", "\xFF", strings.Repeat("x", maxInquiryBytes+1)} {
		if _, err := client.Extract(context.Background(), value); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid input: %v", err)
		}
	}
}
