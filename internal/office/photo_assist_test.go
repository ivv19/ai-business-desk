package office

import (
	"encoding/json"
	"pet-grooming-agent/internal/model"
	"strings"
	"testing"
)

func TestLocalPhotoContextDoesNotCrossBoundaries(t *testing.T) {
	history := []string{"想拍全家福", "在厨房拍一张", "想拍三个人一起做饭"}
	contextText := recentCreativeContext(history)
	if contextText != strings.Join(history[1:], "\n") {
		t.Fatal(contextText)
	}
	for _, blocked := range []string{"不授权拍摄", "不要再联系我了", "拍完退款", "拍摄多少钱", "预约明天拍照"} {
		if got := recentCreativeContext([]string{history[0], blocked}); got != "" {
			t.Fatal(blocked, got)
		}
	}
	s := replyModelSnapshot{contextText: contextText}
	s.InputHash = s.hash("怎么摆？")
	if !s.applies(Lead{}, "怎么摆？") {
		t.Fatal("same inputs should match")
	}
	s.contextText = "换成一个人拍照"
	if s.applies(Lead{}, "怎么摆？") {
		t.Fatal("previous subject changed")
	}
}

func TestModelTipMustRemainRelevantAndReviewable(t *testing.T) {
	if !safePhotoTip("从侧面45度角拍摄。") || safePhotoTip("从侧面181度拍摄。") || safePhotoTip("从侧面45度拍摄，只要99元。") {
		t.Fatal("bounded angle must not allow other numbers")
	}
	if !relevantTip("杯子和水珠怎么拍？", "杯子放在左边，右侧留白。") {
		t.Fatal("optional detail should not discard a relevant answer")
	}
	for _, text := range []string{"给您留档了，拍摄时用侧光。", "拍照款已到账。", "已约好拍摄。", "已经锁档，拍照就行。"} {
		if safePhotoTip(text) {
			t.Errorf("booking or payment leaked: %s", text)
		}
	}
	const text = "拍照时想用硬币当道具，有什么办法？"
	const tip = "用指尖捏住硬币，朝窗边转一下，拍它刚好反光的瞬间。"
	for _, bad := range []string{"拍摄免费", "本店负责当天交付照片", "图片可用作广告", "拍完加我微信", "照片 188 元", "照片\n免费", "已订好，请拍照确认。", "拍完一定好看", "拍摄授权有效", "拍摄后可以转账"} {
		if safePhotoTip(bad) {
			t.Errorf("accepted %s", bad)
		}
	}
	if relevantTip(text, "拍摄时翻翻书。") || !relevantTip(text, tip) {
		t.Fatal("prop should be retained")
	}
	original := replyBasis{Route: "need_info", MissingFields: []string{"service"}, Reply: "请补充"}
	snapshot := replyModelSnapshot{Intent: &replyModelIntent{Status: "used", Topics: []model.Intent{model.IntentPhotoOutcome}, PhotoTip: tip}, InputHash: excerptHash(text)}
	lead := Lead{Scenario: text}
	result := original
	snapshot.assist(lead, "", &result)
	if result.Reply != tip || result.Route != "ready" {
		t.Fatal(result)
	}
	draft := replyDraft{replyBasis: result, ModelIntent: snapshot.Intent, modelInputHash: snapshot.InputHash}
	data, err := json.Marshal(storedReplyDraft{replyDraft: draft, ModelInputHash: snapshot.InputHash})
	if err != nil {
		t.Fatal(err)
	}
	var loaded storedReplyDraft
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	loaded.modelInputHash = loaded.ModelInputHash
	rechecked := original
	loaded.modelSnapshot().assist(lead, "", &rechecked)
	if !sameReplyBasis(result, rechecked) {
		t.Fatal("tip changed on reload")
	}
	other := original
	snapshot.assist(lead, "换个问题", &other)
	if other.Reply != original.Reply {
		t.Fatal("stale hint")
	}
	for _, route := range []string{"handoff", "no_reply", "confirm_slot", "ready"} {
		guarded := replyBasis{Route: route, Reply: "规则"}
		snapshot.assist(lead, "", &guarded)
		if guarded.Reply != "规则" {
			t.Fatal(guarded)
		}
	}
	for _, status := range []string{"timeout", "unavailable", "invalid_output", "unknown", "disabled"} {
		snapshot.Intent.Status = status
		fallback := original
		snapshot.assist(lead, "", &fallback)
		if !sameReplyBasis(fallback, original) {
			t.Fatal(status)
		}
	}
}
