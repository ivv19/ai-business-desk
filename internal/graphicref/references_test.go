package graphicref

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCuratedUsesGoalAndAssetsAsCues(t *testing.T) {
	for _, tc := range []struct{ brief, goal, first string }{
		{"我想展示餐厅空间的高雅、安静", "visit", "margin"},
		{"我有两张设备维修前后对比的照片", "inquiry", "compare"},
		{"第一次拍照的准备清单", "save", "guide"},
		{"", "", "full"},
	} {
		if got := rank(tc.brief, tc.goal, nil)[0].key; got != tc.first {
			t.Fatalf("rank(%q, %q) picked %q, want %q", tc.brief, tc.goal, got, tc.first)
		}
	}
}

func TestCuratedMapsValidatedStyleToLayout(t *testing.T) {
	for _, tc := range []struct{ style, goal, first string }{
		{"暖调纪实", "save", "margin"},
		{"组图展示", "visit", "full"},
		{"步骤清单", "save", "sequence"},
		{"不支持的样式", "visit", "margin"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/owner/graphic/references", nil)
		params := request.URL.Query()
		params.Set("goal", tc.goal)
		params.Set("style", tc.style)
		request.URL.RawQuery = params.Encode()
		curated(recorder, request)
		var got result
		if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil || recorder.Code != http.StatusOK ||
			len(got.Items) != 3 || got.Items[0].ID != tc.first {
			t.Fatalf("style %q produced %+v, want %q first (%v)", tc.style, got, tc.first, err)
		}
	}
}

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCommonsSearchOnlyReturnsCatalogLinks(t *testing.T) {
	client := &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "commons.wikimedia.org" || r.URL.Path != "/w/api.php" || r.URL.Query().Get("gsrnamespace") != "6" {
			t.Fatalf("request left catalog namespace: %s", r.URL)
		}
		if got := r.URL.Query().Get("gsrsearch"); got != "paper texture filetype:bitmap" {
			t.Fatalf("search string was %q", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"query":{"pages":[
			{"pageid":22,"ns":6,"index":1,"title":"File:Wrong.png","imageinfo":[{"descriptionurl":"https://commons.wikimedia.org.untrusted.example/wiki/File:Wrong.png","mime":"image/png"}]},
			{"pageid":31,"ns":6,"index":2,"title":"File:Old paper 1.1.png","imageinfo":[{"descriptionurl":"https://commons.wikimedia.org/wiki/File:Old_paper.png?unneeded=1","mime":"image/png","extmetadata":{"LicenseShortName":{"value":"CC0"}},"url":"https://upload.wikimedia.org/test/private-image.png"}]},
			{"pageid":32,"ns":6,"index":3,"title":"File:Animation.webm","imageinfo":[{"descriptionurl":"https://commons.wikimedia.org/wiki/File:Animation.webm","mime":"video/webm"}]}
		]}}`))}, nil
	})}
	recorder := httptest.NewRecorder()
	searchHandler(client)(recorder, httptest.NewRequest(http.MethodGet, "/api/owner/graphic/reference-search?q=paper%20texture&goal=save", nil))
	var got result
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusOK || got.Status != "ready" || len(got.Items) != 1 {
		t.Fatalf("unexpected response: %+v", got)
	}
	item := got.Items[0]
	if item.ID != "commons-31" || item.Title != "Old paper 1.1" || item.SourceURL != "https://commons.wikimedia.org/wiki/File:Old_paper.png" || item.Usage != "structure_only" || item.Kind != "online" {
		t.Fatalf("unexpected reference: %+v", item)
	}
}

func TestCommonsFailureLeavesCuratedFlowAvailable(t *testing.T) {
	client := &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("retry later"))}, nil
	})}
	recorder := httptest.NewRecorder()
	searchHandler(client)(recorder, httptest.NewRequest(http.MethodGet, "/api/owner/graphic/reference-search?q=paper", nil))
	var got result
	if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusOK || got.Status != "unavailable" || len(got.Items) != 0 {
		t.Fatalf("unexpected response: %+v", got)
	}
}
