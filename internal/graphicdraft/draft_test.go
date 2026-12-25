package graphicdraft

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testBackgroundGenerator func(context.Context, string, string) ([]byte, error)

func (f testBackgroundGenerator) Generate(ctx context.Context, template, style string) ([]byte, error) {
	return f(ctx, template, style)
}

func TestGraphicDraftRoundTrip(t *testing.T) {
	dsn := os.Getenv("OFFICE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set OFFICE_TEST_DATABASE_URL to run the graphic draft database test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"desk_graphic_test_" + hex.EncodeToString(random[:])}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s, err := New(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	ownerRoute := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-Owner") != "yes" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	s.Register(mux, ownerRoute)
	var backgroundPixels bytes.Buffer
	if err := png.Encode(&backgroundPixels, image.NewRGBA(image.Rect(0, 0, 900, 1200))); err != nil {
		t.Fatal(err)
	}
	generated := 0
	s.RegisterBackgrounds(mux, ownerRoute, testBackgroundGenerator(func(_ context.Context, template, style string) ([]byte, error) {
		generated++
		if template != "margin" || style != "paper" {
			t.Errorf("unexpected provider choices: %s / %s", template, style)
		}
		return backgroundPixels.Bytes(), nil
	}))
	call := func(method, path, contentType string, body []byte, owner bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		if owner {
			r.Header.Set("X-Test-Owner", "yes")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d instead of %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	const (
		draftURL    = "/api/owner/graphic/draft"
		approveURL  = "/api/owner/graphic/approve"
		assetsURL   = "/api/owner/graphic/assets"
		versionsURL = "/api/owner/graphic/versions"
	)
	call("GET", draftURL, "", nil, false, 401)
	call("PUT", draftURL, "application/json", []byte(`{"revision":0}`), false, 401)
	call("POST", approveURL, "application/json", []byte(`{"revision":1}`), false, 401)
	call("GET", assetsURL, "", nil, false, 401)
	call("POST", assetsURL, "", nil, false, 401)
	call("GET", versionsURL, "", nil, false, 401)
	call("GET", versionsURL+"/1", "", nil, false, 401)
	call("GET", versionsURL+"/1", "", nil, true, 404)
	call("GET", versionsURL+"/invalid", "", nil, true, 404)
	if versions := call("GET", versionsURL, "", nil, true, 200); strings.TrimSpace(versions.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty version history: %s", versions.Body)
	}
	empty := call("GET", draftURL, "", nil, true, 200)
	if strings.TrimSpace(empty.Body.String()) != `{"draft":null}` {
		t.Fatalf("fresh draft response: %s", empty.Body)
	}
	if assets := call("GET", assetsURL, "", nil, true, 200); strings.TrimSpace(assets.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty asset list: %s", assets.Body)
	}
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 8, 12))); err != nil {
		t.Fatal(err)
	}
	upload := func(name string, payload []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(payload); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		return call("POST", assetsURL, form.FormDataContentType(), body.Bytes(), true, status)
	}
	upload("伪造.png", []byte(`<svg></svg>`), 400)
	first := upload("原图.png", pixels.Bytes(), 201)
	duplicate := upload("另一个名字.png", pixels.Bytes(), 201)
	var stored asset
	if err := json.Unmarshal(first.Body.Bytes(), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Origin != "owner" || stored.Width != 8 || stored.Height != 12 ||
		!bytes.Equal(first.Body.Bytes(), duplicate.Body.Bytes()) {
		t.Fatalf("unexpected stored asset: %+v", stored)
	}
	var otherPixels bytes.Buffer
	if err := png.Encode(&otherPixels, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	second := upload("新上传.png", otherPixels.Bytes(), 201)
	listed := call("GET", assetsURL, "", nil, true, 200)
	if got, want := strings.TrimSpace(listed.Body.String()),
		`{"items":[`+strings.TrimSpace(second.Body.String())+`,`+strings.TrimSpace(first.Body.String())+`]}`; got != want {
		t.Errorf("asset list should return newest upload first with only public asset fields: %s", got)
	}
	call("GET", stored.URL, "", nil, false, 401)
	downloaded := call("GET", stored.URL, "", nil, true, 200)
	if downloaded.Header().Get("Content-Type") != "image/png" || !bytes.Equal(pixels.Bytes(), downloaded.Body.Bytes()) {
		t.Fatal("download changed the user's original photo")
	}
	verify := func(w *httptest.ResponseRecorder, revision, approved int64) {
		t.Helper()
		var value response
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		d := value.Draft
		if d == nil || d.Revision != revision || d.ApprovedRevision != approved ||
			len(d.Assets) != 1 || d.Assets[0] != stored {
			t.Fatalf("unexpected draft at version %d/%d: %+v", revision, approved, d)
		}
	}
	put := func(title string, expected int64, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(saveInput{
			plan: plan{Title: title, AssetIDs: []string{stored.ID}}, revisionInput: revisionInput{Revision: &expected},
		})
		if err != nil {
			t.Fatal(err)
		}
		return call("PUT", draftURL, "application/json", body, true, want)
	}
	verify(put("外景约拍", 0, 200), 1, 0)
	call("POST", approveURL, "application/json", []byte(`{"revision":2}`), true, 409)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":1}`), true, 200), 1, 1)
	verify(put("外景约拍", 1, 200), 1, 1)
	verify(put("风景写真", 1, 200), 2, 0)
	put("旧页覆盖", 1, 409)
	call("POST", approveURL, "application/json", []byte(`{"revision":1}`), true, 409)
	verify(call("GET", draftURL, "", nil, true, 200), 2, 0)
	validBackgroundBody := []byte(`{"template":"margin","style":"paper"}`)
	call("POST", backgroundsPath, "application/json", validBackgroundBody, false, 401)
	call("POST", backgroundsPath, "application/json", []byte(`{"template":"margin","style":"paper","brief":"私密输入"}`), true, 400)
	if capability := call("GET", backgroundsPath+"/capability", "", nil, true, 200); strings.TrimSpace(capability.Body.String()) != `{"available":true}` || generated != 0 {
		t.Fatalf("background capability should not generate anything: %s, calls=%d", capability.Body, generated)
	}
	created := call("POST", backgroundsPath, "application/json", validBackgroundBody, true, 201)
	var bg background
	if err := json.Unmarshal(created.Body.Bytes(), &bg); err != nil || !assetID.MatchString(bg.ID) || bg.Style != "paper" {
		t.Fatalf("invalid generated background metadata: %s (%v)", created.Body, err)
	}
	call("GET", bg.URL, "", nil, false, 401)
	bgDownload := call("GET", bg.URL, "", nil, true, 200)
	if bgDownload.Header().Get("Content-Type") != "image/png" || !bytes.Equal(backgroundPixels.Bytes(), bgDownload.Body.Bytes()) {
		t.Fatal("downloading background changed its bytes")
	}
	call("GET", assetsURL+"/"+bg.ID, "", nil, true, 404)
	if library := call("GET", assetsURL, "", nil, true, 200); !bytes.Equal(library.Body.Bytes(), listed.Body.Bytes()) {
		t.Fatalf("generated background entered original photo library: %s", library.Body)
	}
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":2}`), true, 200), 2, 2)
	validateBackground := func(w *httptest.ResponseRecorder, want *background) {
		t.Helper()
		var value response
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || value.Draft == nil {
			t.Fatalf("invalid background draft response: %s (%v)", w.Body, err)
		}
		if want == nil {
			if value.Draft.Background != nil || value.Draft.BackgroundID != "" {
				t.Fatalf("draft reference should be clear: %s", w.Body)
			}
		} else if value.Draft.Background == nil || *value.Draft.Background != *want || value.Draft.BackgroundID != want.ID {
			t.Fatalf("draft reference doesn't match generated background: %s", w.Body)
		}
	}
	putBackground := func(id string, revision int64, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(saveInput{
			plan:          plan{Title: "风景写真", AssetIDs: []string{stored.ID}, BackgroundID: id},
			revisionInput: revisionInput{Revision: &revision},
		})
		if err != nil {
			t.Fatal(err)
		}
		return call("PUT", draftURL, "application/json", body, true, want)
	}
	validateBackground(call("GET", draftURL, "", nil, true, 200), nil)
	putBackground(strings.Repeat("0", 64), 2, 400)
	adopted := putBackground(bg.ID, 2, 200)
	verify(adopted, 3, 0)
	validateBackground(adopted, &bg)
	call("POST", approveURL, "application/json", []byte(`{"revision":2}`), true, 409)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":3}`), true, 200), 3, 3)
	verify(putBackground(bg.ID, 3, 200), 3, 3)
	validateBackground(call("GET", draftURL, "", nil, true, 200), &bg)
	removed := putBackground("", 3, 200)
	verify(removed, 4, 0)
	validateBackground(removed, nil)
	if generated != 1 {
		t.Fatalf("expected only one explicit generation, got %d calls", generated)
	}

	// The archive remains available after advancing the active revision.
	archived := call("GET", versionsURL+"/3", "", nil, true, 200)
	verify(archived, 3, 3)
	validateBackground(archived, &bg)
	verify(call("GET", versionsURL+"/1", "", nil, true, 200), 1, 1)
	verify(call("GET", draftURL, "", nil, true, 200), 4, 0)

	modern := plan{Title: "风景写真", AssetIDs: []string{stored.ID}, Format: "pages", Recipe: "asym", Font: "vertical",
		PageCount: 2, Variant: 1, PageVariants: []int{0, 4}, CropFrames: []int{0, 3, 0, 0, 0, 0, 0, 0}}
	putModern := func(layout plan, revision int64, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(saveInput{plan: layout, revisionInput: revisionInput{Revision: &revision}})
		if err != nil {
			t.Fatal(err)
		}
		return call("PUT", draftURL, "application/json", body, true, want)
	}
	verify(putModern(modern, 4, 200), 5, 0)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":5}`), true, 200), 5, 5)
	verify(putModern(modern, 5, 200), 5, 5)
	newPage := modern
	newPage.PageVariants = []int{0, 5}
	verify(putModern(newPage, 5, 200), 6, 0)
	call("POST", approveURL, "application/json", []byte(`{"revision":5}`), true, 409)
	archived = call("GET", versionsURL+"/5", "", nil, true, 200)
	verify(archived, 5, 5)
	var saved response
	if err := json.Unmarshal(archived.Body.Bytes(), &saved); err != nil || saved.Draft == nil {
		t.Fatalf("cannot read archived page layout: %s", archived.Body)
	}
	old := saved.Draft
	if old.Format != modern.Format || old.Recipe != modern.Recipe || old.Font != modern.Font || old.PageCount != modern.PageCount ||
		old.Variant != modern.Variant || !slices.Equal(old.PageVariants, modern.PageVariants) || !slices.Equal(old.CropFrames, modern.CropFrames) {
		t.Fatalf("archived layout fields changed: %+v", old)
	}
	listedVersions := call("GET", versionsURL, "", nil, true, 200)
	var history struct {
		Items []versionSummary `json:"items"`
	}
	if err := json.Unmarshal(listedVersions.Body.Bytes(), &history); err != nil || len(history.Items) != 6 ||
		history.Items[0] != (versionSummary{Revision: 6, Title: "风景写真", Format: "pages"}) ||
		history.Items[1].ApprovedRevision != 5 || history.Items[5].Title != "外景约拍" {
		t.Fatalf("unexpected version history: %s (%v)", listedVersions.Body, err)
	}

	// Simulate upgrading a database that already contains an approved active draft.
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":6}`), true, 200), 6, 6)
	if _, err := pool.Exec(ctx, `DROP TABLE desk_graphic_exports, desk_graphic_versions`); err != nil {
		t.Fatal(err)
	}
	if _, err := New(ctx, pool); err != nil {
		t.Fatal(err)
	}
	verify(call("GET", versionsURL+"/6", "", nil, true, 200), 6, 6)

	ready := make(chan struct{})
	codes := make(chan int, 2)
	for _, title := range []string{"并发改稿甲", "并发改稿乙"} {
		base := int64(6)
		body, err := json.Marshal(saveInput{plan: plan{Title: title, AssetIDs: []string{stored.ID}}, revisionInput: revisionInput{Revision: &base}})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-ready
			req := httptest.NewRequestWithContext(ctx, "PUT", draftURL, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Owner", "yes")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)
			codes <- res.Code
		}()
	}
	close(ready)
	got := []int{<-codes, <-codes}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatalf("concurrent saves produced statuses %v", got)
	}
	verify(call("GET", versionsURL+"/6", "", nil, true, 200), 6, 6)
	verify(call("GET", versionsURL+"/7", "", nil, true, 200), 7, 0)
	verify(putModern(modern, 7, 200), 8, 0)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":8}`), true, 200), 8, 8)
	adjusted := modern
	adjusted.CropFrames = []int{0, 5, 0, 0, 0, 0, 0, 0}
	verify(putModern(adjusted, 8, 200), 9, 0)
	savedCrop := call("GET", versionsURL+"/8", "", nil, true, 200)
	verify(savedCrop, 8, 8)
	if err := json.Unmarshal(savedCrop.Body.Bytes(), &saved); err != nil || saved.Draft == nil || !slices.Equal(saved.Draft.CropFrames, modern.CropFrames) {
		t.Fatalf("archived crop changed: %s (%v)", savedCrop.Body, err)
	}
	if strings.Contains(savedCrop.Body.String(), `"art_direction"`) || strings.Contains(savedCrop.Body.String(), `"focal_x"`) {
		t.Fatalf("archived layout was switched to an art direction: %s", savedCrop.Body)
	}
	left, middle := 0, 50
	styled := adjusted
	styled.ArtDirection, styled.FocalX, styled.FocalY, styled.ProtectMain = "photo", &left, &middle, true
	if invalid := styled.normalize(); invalid != "" {
		t.Fatal(invalid)
	}
	withArt := putModern(styled, 9, 200)
	verify(withArt, 10, 0)
	if !strings.Contains(withArt.Body.String(), `"focal_x":0`) {
		t.Fatalf("explicit zero focal point was dropped: %s", withArt.Body)
	}
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":10}`), true, 200), 10, 10)
	verify(putModern(styled, 10, 200), 10, 10)
	changedArt := styled
	changedArt.FocalX = &middle
	verify(putModern(changedArt, 10, 200), 11, 0)
	call("POST", approveURL, "application/json", []byte(`{"revision":10}`), true, 409)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":11}`), true, 200), 11, 11)
	archivedArt := call("GET", versionsURL+"/10", "", nil, true, 200)
	verify(archivedArt, 10, 10)
	if err := json.Unmarshal(archivedArt.Body.Bytes(), &saved); err != nil || saved.Draft == nil || !samePlan(saved.Draft.plan, styled) {
		t.Fatalf("archived render plan changed: %s (%v)", archivedArt.Body, err)
	}
	var oldHash, newHash string
	if err := pool.QueryRow(ctx, `SELECT old.approved_hash, new.approved_hash FROM desk_graphic_versions old
		CROSS JOIN desk_graphic_versions new WHERE old.revision=10 AND new.revision=11`).Scan(&oldHash, &newHash); err != nil || oldHash == newHash {
		t.Fatalf("changed focal point did not receive its own approval digest (%v)", err)
	}

	const exportV11 = versionsURL + "/11/export"
	const exportV12 = versionsURL + "/12/export"
	firstZIP := testExportZIP(t, backgroundPixels.Bytes(), "原稿")
	call("GET", exportV11, "", nil, false, 401)
	call("PUT", exportV11, exportZIP, firstZIP, false, 401)
	call("GET", exportV11, "", nil, true, 404)
	call("GET", versionsURL+"/9/export", "", nil, true, 409)
	call("PUT", versionsURL+"/9/export", exportZIP, firstZIP, true, 409)
	call("GET", versionsURL+"/999/export", "", nil, true, 404)
	call("PUT", exportV11, exportPNG, backgroundPixels.Bytes(), true, 400)
	badLocalHeader := slices.Clone(firstZIP)
	badLocalHeader[30] = '9'
	call("PUT", exportV11, exportZIP, badLocalHeader, true, 400)
	call("PUT", exportV11, exportZIP, firstZIP, true, 201)
	call("PUT", exportV11, exportZIP, testExportZIP(t, backgroundPixels.Bytes(), "另一版"), true, 200)
	assertExport := func(path, contentType string, want []byte) {
		t.Helper()
		file := call("GET", path, "", nil, true, 200)
		if file.Header().Get("Content-Type") != contentType || !bytes.Equal(file.Body.Bytes(), want) {
			t.Fatalf("stored export %s returned a different file or MIME type", path)
		}
	}
	assertExport(exportV11, exportZIP, firstZIP)

	cover := plan{Title: "单页封面", AssetIDs: []string{stored.ID}, Format: "cover"}
	verify(putModern(cover, 11, 200), 12, 0)
	call("GET", exportV12, "", nil, true, 409)
	verify(call("POST", approveURL, "application/json", []byte(`{"revision":12}`), true, 200), 12, 12)
	call("PUT", exportV12, exportZIP, firstZIP, true, 400)
	call("PUT", exportV12, exportPNG, []byte("not a PNG"), true, 400)
	call("PUT", exportV12, exportPNG, backgroundPixels.Bytes(), true, 201)
	assertExport(exportV12, exportPNG, backgroundPixels.Bytes())
	assertExport(exportV11, exportZIP, firstZIP)
}

func testExportZIP(t *testing.T, pixels []byte, caption string) []byte {
	t.Helper()
	var output bytes.Buffer
	writer := zip.NewWriter(&output)
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"01-封面.png", pixels},
		{"02-内页.png", pixels},
		{"发布文案.txt", []byte(caption)},
	} {
		size := uint64(len(file.data))
		entry, err := writer.CreateRaw(&zip.FileHeader{Name: file.name, Flags: 0x0800, Method: zip.Store,
			CRC32: crc32.ChecksumIEEE(file.data), CompressedSize64: size, UncompressedSize64: size})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestPlanNormalizeLayout(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input plan
		valid bool
		pages int
	}{
		{"legacy", plan{}, true, 0},
		{"orphan recipe", plan{Recipe: "hero"}, false, 0},
		{"cover defaults", plan{Format: "cover"}, true, 1},
		{"collage page count", plan{Format: "collage", PageCount: 2}, false, 0},
		{"pages match variants", plan{Format: "pages", PageCount: 3, PageVariants: []int{0, 5, 10000}}, true, 3},
		{"pages truncated variants", plan{Format: "pages", PageCount: 3, PageVariants: []int{0, 5}}, false, 0},
		{"page variant out of range", plan{Format: "pages", PageCount: 1, PageVariants: []int{10001}}, false, 0},
		{"strip page count", plan{Format: "strip", PageCount: 1}, false, 0},
		{"continuous strips forbid per-page variants", plan{Format: "strip", PageVariants: []int{0, 1}}, false, 0},
		{"strip defaults", plan{Format: "strip"}, true, 2},
		{"invalid font", plan{Format: "pages", Font: "invalid"}, false, 0},
		{"collage crop choices", plan{Format: "collage", CropFrames: []int{0, 2, 4, 5}}, true, 1},
		{"incomplete frame choices", plan{Format: "pages", PageCount: 2, CropFrames: []int{0, 2, 4, 5}}, false, 0},
		{"continuous strips forbid independent crop", plan{Format: "strip", CropFrames: make([]int, 8)}, false, 0},
		{"legacy forbids explicit crop", plan{CropFrames: []int{0, 2, 4, 5}}, false, 0},
		{"invalid crop index", plan{Format: "cover", CropFrames: []int{0, 2, 6, 5}}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.input
			if got := input.normalize(); (got == "") != tc.valid || tc.valid && input.PageCount != tc.pages {
				t.Fatalf("normalization of %+v returned %q and page count %d", tc.input, got, input.PageCount)
			}
		})
	}
}

func TestPlanNormalizeCoverArt(t *testing.T) {
	assets := []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}
	left, right, outside := 0, 100, 101
	for _, tc := range []struct {
		name  string
		input plan
		valid bool
	}{
		{"old cover", plan{Format: "cover", AssetIDs: assets}, true},
		{"complete focal bounds", plan{Format: "cover", ArtDirection: "photo", AssetIDs: assets, FocalX: &left, FocalY: &right}, true},
		{"alternate main with safe framing", plan{Format: "collage", ArtDirection: "story", AssetIDs: assets, LeadIndex: 1, ProtectMain: true}, true},
		{"pages with question direction", plan{Format: "pages", ArtDirection: "question", AssetIDs: assets}, true},
		{"unsupported direction", plan{Format: "cover", ArtDirection: "viral", AssetIDs: assets}, false},
		{"unknown main", plan{Format: "cover", ArtDirection: "photo", AssetIDs: assets, LeadIndex: 2}, false},
		{"negative main", plan{Format: "cover", ArtDirection: "photo", AssetIDs: assets, LeadIndex: -1}, false},
		{"missing photo", plan{Format: "cover", ArtDirection: "photo"}, false},
		{"partial focal pair", plan{Format: "cover", ArtDirection: "photo", AssetIDs: assets, FocalX: &left}, false},
		{"focal outside photo", plan{Format: "cover", ArtDirection: "photo", AssetIDs: assets, FocalX: &left, FocalY: &outside}, false},
		{"orphan focus", plan{Format: "cover", AssetIDs: assets, FocalX: &left, FocalY: &right}, false},
		{"legacy layout", plan{ArtDirection: "photo", AssetIDs: assets}, false},
		{"continuous strip", plan{Format: "strip", ArtDirection: "photo", AssetIDs: assets}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.input
			if got := input.normalize(); (got == "") != tc.valid {
				t.Fatalf("normalization of %+v returned %q", tc.input, got)
			}
		})
	}
}
