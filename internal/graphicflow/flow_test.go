package graphicflow

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestRecipesReturnNewLayoutsForEveryFormat(t *testing.T) {
	for _, format := range []string{"cover", "collage", "pages", "strip"} {
		t.Run(format, func(t *testing.T) {
			query := url.Values{"format": {format}, "count": {"1"}, "brief": {"想要稍微有点杂志留白"}}
			var recipeKeys []string
			for page := 0; page < 3; page++ {
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, route+"recipes?"+query.Encode(), nil)
				recipesHandler(recorder, request)
				var result recipeResults
				if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || recorder.Code != http.StatusOK {
					t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
				}
				want := 3
				if page == 2 {
					want = 0
				}
				if len(result.Items) != want || result.Exhausted != (page > 0) {
					t.Fatalf("page %d result = %+v", page, result)
				}
				for _, item := range result.Items {
					if slices.Contains(recipeKeys, item.Recipe) || item.Format != format || item.SourceKind != "curated" {
						t.Fatalf("duplicate or invalid sample: %+v", item)
					}
					recipeKeys = append(recipeKeys, item.Recipe)
					query.Add("seen", item.ID)
				}
			}
		})
	}
}

func TestVisionAcceptsBoundedThumbnailsAndOnlyTypedCues(t *testing.T) {
	var binary bytes.Buffer
	if err := png.Encode(&binary, image.NewRGBA(image.Rect(0, 0, 28, 16))); err != nil {
		t.Fatal(err)
	}
	input := analyzeInput{Brief: "室内门店，要留空", Goal: "visit", Kind: "reference",
		Images: []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(binary.Bytes())}}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	provider := deepseek{key: "fixture", client: testTransport(func(request *http.Request) *http.Response {
		if request.URL.String() != deepseekOrigin+"/chat/completions" {
			t.Error("unexpected provider endpoint", request.URL)
		}
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload.Model != "deepseek-flash" ||
			len(payload.Messages) != 2 || !bytes.Contains(payload.Messages[1].Content, []byte("data:image/jpeg;base64,")) ||
			!bytes.Contains(payload.Messages[1].Content, []byte(input.Brief)) {
			t.Errorf("invalid Flash vision payload: %v", err)
		}
		return respond(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"type\":\"json_object\",\"subject\":\"space\",\"space\":\"top\",\"title_flow\":\"vertical\",\"recipe\":\"editorial\"}"}}]}`)
	})}
	recorder := httptest.NewRecorder()
	provider.analyzeHandler(recorder, httptest.NewRequest(http.MethodPost, route+"analyze", bytes.NewReader(body)))
	var result analysis
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || result.Mode != "model" ||
		result.PreferredRecipe != "editorial" || !strings.Contains(result.Suggestion, "顶部") && !strings.Contains(result.Suggestion, "上方") ||
		!strings.Contains(result.Suggestion, "竖排") {
		t.Fatalf("invalid analysis result %+v [%s]", result, recorder.Body.String())
	}
	if _, err := visionAnalysis(`{"subject":"space","space":"left","title_flow":"vertical","recipe":"editorial","cta":"巨量转化"}`, "reference"); err == nil {
		t.Fatal("unexpected provider fields were accepted")
	}
	if _, ok := parsePreview("data:image/png;base64,ZGVtbw=="); ok {
		t.Fatal("invalid PNG was accepted")
	}
}

func TestWebReferencesRequireFetchedEvidenceAndRemoveDuplicates(t *testing.T) {
	provider := deepseek{key: "fixture", client: testTransport(func(request *http.Request) *http.Response {
		switch request.URL.Path {
		case "/v1/tools/search":
			return respond(`{"results":[{"url":"https://example.com/collage?utm_source=test"},{"url":"https://example.com/collage#about"},{"url":"https://example.com/split"},{"url":"http://127.0.0.1/private"},{"url":"https://example.com/empty","summary":"photo grid 斜切拼贴"}]}`)
		case "/v1/tools/fetch":
			var input map[string]string
			_ = json.NewDecoder(request.Body).Decode(&input)
			switch input["url"] {
			case "https://example.com/collage":
				return respond(fmt.Sprintf(`{"title":"Photo grid","content":%q}`, strings.Repeat("Use a contact sheet when reviewing an arrangement of five pictures.\n", 3)))
			case "https://example.com/split":
				return respond(fmt.Sprintf(`{"title":"Side by side","content":%q}`, strings.Repeat("Compare two pictures side by side, aligned along an edge for readability.\n", 3)))
			case "https://example.com/empty":
				return respond(`{"title":"Please log in","content":""}`)
			default:
				t.Errorf("unexpected URL got fetched: %q", input["url"])
			}
		default:
			t.Error("unexpected provider endpoint", request.URL)
		}
		return respond(`{}`)
	})}
	input := webInput{Brief: "拼图", Format: "collage", Count: 3}
	first := provider.findWebReferences(context.Background(), input)
	if first.Status != "ready" || len(first.Items) != 2 || first.Items[0].SourceURL != "https://example.com/collage" ||
		first.Items[0].Recipe != "contact" || first.Items[1].Recipe != "split" || first.Items[0].Evidence == "" || first.Items[0].ObservedAt == "" {
		t.Fatalf("unexpected verified references: %+v", first)
	}
	input.Seen = []string{first.Items[0].ID}
	second := provider.findWebReferences(context.Background(), input)
	if second.Status != "ready" || len(second.Items) != 1 || second.Items[0].Recipe != "split" {
		t.Fatalf("unexpected reference after switching batch: %+v", second)
	}
}

type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request), nil }

func testTransport(fn transport) *http.Client {
	return &http.Client{Transport: fn}
}

func respond(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}
