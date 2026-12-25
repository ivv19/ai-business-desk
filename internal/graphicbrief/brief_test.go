package graphicbrief

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pet-grooming-agent/internal/model"
)

func TestBriefRoutingAndModelFallback(t *testing.T) {
	body := `{"brief":"工业设备维修，想让人收藏。照片有细节。","goal":"save"}`
	for _, test := range []struct {
		name, modelJSON, title, mode, style string
	}{
		{"no provider", "", "设备维修，值得留意的细节", "local", "细节特写"},
		{"grounded model excerpt", `{"subject":"工业设备维修","style_terms":["步骤清单"]}`, "工业设备维修，值得留意的细节", "model", "步骤清单"},
		{"new fact rejected", `{"subject":"杭州上门维修","style_terms":["步骤清单"]}`, "设备维修，值得留意的细节", "local", "细节特写"},
		{"unsupported style rejected", `{"subject":"工业设备维修","style_terms":["已经爆单"]}`, "设备维修，值得留意的细节", "local", "细节特写"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var provider *model.Client
			if test.modelJSON != "" {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var sent struct {
						Messages []struct{ Content, Role string }
						Tools    json.RawMessage
					}
					if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || len(sent.Messages) != 2 || len(sent.Tools) != 0 {
						t.Errorf("bad request to creative provider: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var user input
					if json.Unmarshal([]byte(sent.Messages[1].Content), &user) != nil || user.Goal != "save" || !strings.Contains(user.Brief, "设备维修") {
						t.Error("provider did not receive the expected owner's brief and goal")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": test.modelJSON}}},
					})
				}))
				defer server.Close()
				var err error
				provider, err = model.New(model.Config{BaseURL: server.URL, Model: "graphic-fixture"})
				if err != nil {
					t.Fatal(err)
				}
			}
			mux := http.NewServeMux()
			Register(mux, func(next http.HandlerFunc) http.HandlerFunc { return next }, provider)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/owner/graphic/brief", strings.NewReader(body)))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d", response.Code)
			}
			var result output
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Title != test.title || result.Mode != test.mode || result.Goal != "save" || !strings.Contains(result.Caption, "收藏") ||
				len(result.StyleTerms) != 1 || result.StyleTerms[0] != test.style {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
}
