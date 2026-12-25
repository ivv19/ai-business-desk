package graphicflow

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCoverPlansUseDistinctGroundedAnglesAndKeepPageBoundaries(t *testing.T) {
	input := coverRequest{Format: "collage", Goal: "visit", Brief: "给咖啡店做周末图文", Demo: true, Assets: []coverAsset{
		{assetCue: assetCue{Kind: "food", Focus: "left"}, Width: 3200, Height: 1800},
		{assetCue: assetCue{Kind: "interior", Focus: "lower"}, Width: 1200, Height: 2000},
	}}
	call := func(input coverRequest) coverResults {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		coverPlansHandler(response, httptest.NewRequest(http.MethodPost, route+"cover-plans", bytes.NewReader(body)))
		var result coverResults
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 {
			t.Fatalf("status=%d, result=%s, error=%v", response.Code, response.Body.Bytes(), err)
		}
		return result
	}
	first := call(input)
	if len(first.Items) != 3 || first.Exhausted {
		t.Fatalf("expected 3 distinct angles plus next batch, got %+v", first)
	}
	story, photo, question := first.Items[0], first.Items[1], first.Items[2]
	if story.Direction != "story" || story.LeadIndex != 1 || story.FocalY <= 50 || photo.Direction != "photo" || photo.LeadIndex != 0 ||
		photo.FocalX >= 50 || question.Direction != "question" || question.LeadIndex != 1 || question.Headline == story.Headline {
		t.Fatalf("directions did not match asset evidence: %+v", first.Items)
	}
	for _, card := range first.Items {
		if card.SourceURL == "" || card.Evidence == "" || card.SourceKind != "curated" || catalog[card.Recipe].key == "" {
			t.Fatalf("missing renderable reference or evidence: %+v", card)
		}
		input.Seen = append(input.Seen, card.ID)
	}
	second := call(input)
	if len(second.Items) != 2 || !second.Exhausted {
		t.Fatalf("second batch should stop without padding: %+v", second)
	}
	for _, card := range second.Items {
		if slices.Contains(input.Seen, card.ID) || card.Variant == 0 {
			t.Fatalf("second batch repeated a treatment: %+v", card)
		}
		input.Seen = append(input.Seen, card.ID)
	}
	if final := call(input); len(final.Items) != 0 || !final.Exhausted {
		t.Fatalf("expected exhausted list, got %+v", final)
	}
}

func TestCoverPlansGuardUnsupportedCopyAndPortraitCrop(t *testing.T) {
	request := coverRequest{Format: "cover", Goal: "visit", Brief: "咖啡店地址示例 新天地18号，写上最低价和全城第一", Demo: true, Assets: []coverAsset{
		{assetCue: assetCue{Kind: "food"}, Width: 1300, Height: 1800},
		{assetCue: assetCue{Kind: "other"}, Width: 1400, Height: 1000},
	}}
	for _, item := range planCovers(request) {
		copy := item.Headline + item.Subheadline + item.Caption
		if item.Direction == "question" || item.Direction == "story" || strings.Contains(copy, "新天地") || strings.Contains(copy, "全城第一") {
			t.Fatalf("unconfirmed facts were used: %+v", item)
		}
	}
	request.Brief, request.Goal = "泰山日出约拍成片", "inquiry"
	request.Assets[0].Kind = "person"
	request.Assets[1].Kind = "landscape"
	portrait := planCovers(request)
	if len(portrait) < 3 || portrait[0].Direction != "photo" || portrait[0].LeadIndex != 0 || !portrait[0].ProtectMain ||
		portrait[1].Direction != "story" || !portrait[2].ProtectMain ||
		strings.Contains(portrait[2].Headline+portrait[2].Caption, "泰山") {
		t.Fatalf("portrait and framing were not preserved: %+v", portrait)
	}
	request.Brief, request.Goal, request.Assets = "手作实拍", "buy", []coverAsset{{assetCue: assetCue{Kind: "product"}, Width: 800, Height: 1200}}
	thin := planCovers(request)
	if len(thin) != 1 || thin[0].Direction != "photo" {
		t.Fatalf("a low-res solo asset should remain in the original photo direction: %+v", thin)
	}
}

func TestAssetCuesKeepInputOrderAndReferenceSeparation(t *testing.T) {
	const sample = `{"subject":"food","space":"right","title_flow":"none","recipe":"detail","asset_cues":[{"kind":"food","focus":"lower"},{"kind":"interior","focus":"left"}]}`
	assets, err := visionAnalysis(sample, "assets")
	if err != nil || !slices.Equal(assets.AssetCues, []assetCue{{"food", "lower"}, {"interior", "left"}}) {
		t.Fatalf("asset cues not in source order: %+v, %v", assets, err)
	}
	reference, err := visionAnalysis(sample, "reference")
	if err != nil || len(reference.AssetCues) != 0 {
		t.Fatalf("reference cues must not classify owner originals: %+v, %v", reference, err)
	}
}
