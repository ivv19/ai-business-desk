package retrieval

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMatchUsesOnlyCandidatesAndAbstainsOnAmbiguity(t *testing.T) {
	candidates := []Candidate{
		{ID: "policy-1", Title: "原片交付", Text: "只给初修 JPEG，不附 RAW。"},
		{ID: "policy-2", Title: "改期须知", Text: "距拍摄前 48 小时可改期一次。"},
	}
	const question = "会给吗，相机直接导出来的那些没有修的底片？"
	for _, tc := range []struct {
		name    string
		vectors string
		wantID  string
	}{
		{"relevant", `[[1,0,0],[2,0,0],[0,1,0]]`, "policy-1"},
		{"below gate", `[[1,0,0],[0.6,0.8,0],[0,0,1]]`, ""},
		{"too close", `[[1,0,0],[1,0,0],[0.99,0.14,0]]`, ""},
		{"tie", `[[1,0,0],[1,0,0],[1,0,0]]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fakeOllama(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/embed" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var value struct {
					Model    string   `json:"model"`
					Input    []string `json:"input"`
					Truncate *bool    `json:"truncate"`
				}
				if err := json.NewDecoder(r.Body).Decode(&value); err != nil {
					t.Errorf("cannot decode request: %v", err)
				}
				if value.Model != "bge-m3" || value.Truncate == nil || *value.Truncate || len(value.Input) != 3 ||
					value.Input[0] != question || value.Input[1] != candidates[0].Title+"\n"+candidates[0].Text ||
					value.Input[2] != candidates[1].Title+"\n"+candidates[1].Text {
					t.Errorf("unexpected embedding inputs %+v", value)
				}
				_, _ = w.Write([]byte(`{"model":"bge-m3:latest","embeddings":` + tc.vectors + `}`))
			})
			match, ok, err := client.Match(context.Background(), question, candidates)
			if err != nil || ok != (tc.wantID != "") || match.ID != tc.wantID {
				t.Fatalf("Match = %+v, %t, %v", match, ok, err)
			}
			if ok && match.Score != 1 {
				t.Fatalf("expected normalized identical vectors, got %+v", match)
			}
		})
	}
}

func TestRejectNonLocalOrUncalibratedEndpoint(t *testing.T) {
	if got, err := New("", ""); got != nil || err != nil {
		t.Fatalf("disabled client = %v, %v", got, err)
	}
	for _, endpoint := range []string{"https://127.0.0.1:11434", "http://192.168.0.10:11434", "http://localhost.example.com:11434",
		"http://127.0.0.1/api/embed", "http://127.0.0.1/?secret=1", "http://alice@127.0.0.1", "http://127.0.0.1:99999"} {
		if got, err := New(endpoint, "bge-m3"); got != nil || err == nil {
			t.Fatalf("accepted invalid endpoint %q", endpoint)
		}
	}
	if got, err := New("http://localhost:11434", "different-model"); got != nil || err == nil {
		t.Fatal("accepted a model without retrieval gates")
	}
	client, err := New("http://localhost:11434/", "bge-m3:latest")
	if err != nil || client.endpoint != "http://127.0.0.1:11434/api/embed" {
		t.Fatalf("localhost endpoint: %+v, %v", client, err)
	}
}

func TestBadEmbeddingOutputAndRequestLimits(t *testing.T) {
	for _, body := range []string{
		`{"model":"other","embeddings":[[1,0],[1,0]]}`,
		`{"model":"bge-m3","embeddings":[[1,0]]}`,
		`{"model":"bge-m3","embeddings":[[1,0],[1,0,1]]}`,
		`{"model":"bge-m3","embeddings":[[1,0],[0,0]]}`,
		`{"model":"bge-m3","embeddings":[[1,0],[1,0]]}` + strings.Repeat(" ", maxResponse+1),
	} {
		client := fakeOllama(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
		if _, match, err := client.Match(context.Background(), "问题", []Candidate{{ID: "a", Text: "规则"}}); match || err == nil {
			t.Fatal("accepted invalid or oversized embedding response")
		}
	}
	client := fakeOllama(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent an invalid request to Ollama") })
	all := make([]Candidate, MaxCandidates+1)
	if _, match, err := client.Match(context.Background(), "问题", all); match || err == nil {
		t.Fatal("accepted too many candidates")
	}
	duplicate := []Candidate{{ID: "a", Text: "规则一"}, {ID: "a", Text: "规则二"}}
	if _, match, err := client.Match(context.Background(), "问题", duplicate); match || err == nil {
		t.Fatal("accepted contradictory duplicate IDs")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, match, err := client.Match(ctx, "问题", duplicate[:1]); match || !errors.Is(err, context.Canceled) {
		t.Fatalf("client did not observe explicit cancellation: %v", err)
	}
}

func TestDoesNotFollowRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("followed redirect with approved private payload")
	}))
	defer destination.Close()
	client := fakeOllama(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	})
	if _, match, err := client.Match(context.Background(), "问题", []Candidate{{ID: "a", Text: "政策"}}); match || err == nil {
		t.Fatal("redirect was not rejected")
	}
}

func fakeOllama(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := New("http://localhost:"+address.Port(), "bge-m3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.http.CloseIdleConnections)
	return client
}
