package experience

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/reception"
)

var rawPolicy = knowledge.Fact{
	Key: "raw-photos", Kind: "policy", Title: "原片交付", Text: "交付 JPEG，不提供 RAW。",
	Filename: "预约须知.pdf", Page: 2, Version: 3,
}

func TestPreviewKeepsEvidenceAcrossStyles(t *testing.T) {
	for _, style := range []string{"warm", "concise", "professional"} {
		result := buildPreview(replyInput{Question: "全部照片都会发给我吗？", Style: style}, []knowledge.Fact{rawPolicy})
		if result.Status != "grounded" || !strings.Contains(result.Reply, rawPolicy.Text) ||
			len(result.References) != 1 || result.References[0] != referenceFor(rawPolicy) {
			t.Fatalf("missing evidence in %s preview: %+v", style, result)
		}
		if (style == "concise") != (result.Reply == rawPolicy.Text) {
			t.Fatalf("unexpected %s tone: %q", style, result.Reply)
		}
	}
}

func TestPreviewShowsOnlyReferencePriceAndChecksActualTime(t *testing.T) {
	facts := []knowledge.Fact{{Key: "photo", Kind: "package", Title: "单人外景写真",
		Applicability: "单人、仅限工作日", PriceMinor: 59950, Filename: "外景价目.xlsx", Sheet: "报价", Line: 2, Version: 1}}
	result := buildPreview(replyInput{Question: "单人外景写真多少钱？周末有空吗？", Style: "concise"}, facts)
	if result.Status != "needs_confirmation" || len(result.References) != 1 ||
		!strings.Contains(result.Reply, "参考价是 599.50 元") ||
		!strings.Contains(result.Reply, "周六还是周日") || !strings.Contains(result.Reply, "仅限工作日") {
		t.Fatalf("an estimate must retain its scope: %+v", result)
	}
	result = buildPreview(replyInput{Question: "照片拍完多少钱？我觉得应该是 499 元", Style: "concise"}, facts)
	if result.Status != "needs_confirmation" || len(result.References) != 0 || strings.Contains(result.Reply, "499") || strings.Contains(result.Reply, "599") {
		t.Fatalf("unmatched pricing must not be sent: %+v", result)
	}
}

func TestPreviewCanCiteOneAnswerAndAskForMissingDetails(t *testing.T) {
	result := buildPreview(replyInput{Question: "原片给我吗，还想问你今天有空吗？", Style: "warm"}, []knowledge.Fact{rawPolicy})
	if result.Status != "needs_confirmation" || len(result.References) != 1 ||
		!strings.Contains(result.Reply, rawPolicy.Text) || !strings.Contains(result.Reply, "今天") ||
		!strings.Contains(result.Reply, "方便几点") {
		t.Fatalf("a live question should keep verified static facts: %+v", result)
	}
}

func TestPreviewOffersConcretePhotoAdviceWithoutPretendingToCiteTheStore(t *testing.T) {
	const question = "想拍生日照，面对镜头我就僵，能保证出片吗？"
	want := strings.Join(reception.PhotoConsultation(question, nil).Lines, "")
	for _, style := range []string{"warm", "professional", "concise"} {
		got := buildPreview(replyInput{Question: question, Style: style}, nil)
		if got.Status != "suggestion" || len(got.References) != 0 || !strings.Contains(got.Reply, "蜡烛") ||
			!strings.HasPrefix(got.Reply, want) || includes(got.Reply, "记下了", "好的，", "请负责人", "您方便说一下", "保证出片") {
			t.Errorf("%s lost the customer's concern: %+v", style, got)
		}
	}
	got := buildPreview(replyInput{Question: "周六下午能拍吗？周一早上要发，精修先给一张来得及不？", Style: "warm"}, nil)
	if got.Status != "needs_confirmation" || !strings.Contains(got.Reply, "周一早上") || !strings.Contains(got.Reply, "周六下午") ||
		strings.Count(got.Reply, "？") > 1 || includes(got.Reply, "预约成功", "这几个时间", "记下了") {
		t.Fatalf("delivery deadline became another slot: %+v", got)
	}
}

func TestPhotoPreviewProtectsPolicyBoundaries(t *testing.T) {
	q := replyInput{Question: "写真还要给商场投广告，个人使用的价格能全包吗？", Style: "warm"}
	fact := knowledge.Fact{Title: "商用说明", Kind: "policy", Key: "commercial-use", Text: "商场广告需单独签订使用协议。"}
	unknown := buildPreview(q, nil)
	if unknown.Status != "needs_confirmation" || len(unknown.References) != 0 || !strings.Contains(unknown.Reply, "广告") {
		t.Fatalf("missing policy must not imply consent: %+v", unknown)
	}
	got := buildPreview(q, []knowledge.Fact{fact})
	if len(got.References) != 1 || got.Reply != fact.Text {
		t.Fatalf("a specific policy must supersede a general answer: %+v", got)
	}
	other := fact
	other.Text = "允许公开投放。"
	conflict := buildPreview(q, []knowledge.Fact{fact, other})
	if conflict.Status != "conflict" || len(conflict.References) != 2 || includes(conflict.Reply, fact.Text, other.Text) {
		t.Fatalf("conflicting policies leaked: %+v", conflict)
	}
	stop := buildPreview(replyInput{Question: "写真不拍了，别再联系我。", Style: "warm"}, []knowledge.Fact{fact})
	if stop.Status != "no_reply" || stop.Reply != "" || len(stop.References) > 0 {
		t.Fatalf("customer opted out: %+v", stop)
	}
}

func TestPreviewWithholdsConflictingPolicy(t *testing.T) {
	conflicting := rawPolicy
	conflicting.Key = "photo-raw"
	conflicting.Text, conflicting.Filename = "全部发原始 RAW。", "活动须知.txt"
	result := buildPreview(replyInput{Question: "原片怎么给？", Style: "concise"}, []knowledge.Fact{rawPolicy, conflicting})
	if result.Status != "conflict" || len(result.References) != 2 || strings.Contains(result.Reply, rawPolicy.Text) ||
		strings.Contains(result.Reply, conflicting.Text) {
		t.Fatalf("disputed knowledge must be marked for review: %+v", result)
	}
}

func TestPreviewRejectsMalformedRequestBeforeLookup(t *testing.T) {
	svc := New(nil)
	for _, body := range []string{
		`{"question":"", "style":"warm"}`,
		`{"question":"请问价格？", "style":"funny"}`,
		`{"question":"原片", "style":"warm", "workspace":"other"}`,
		`{"question":"原片", "style":"warm"} {}`,
	} {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/owner/experience/reply", strings.NewReader(body))
		svc.previewReply(res, req)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("expected validation failure for %s, got %d", body, res.Code)
		}
	}
}

func TestPreviewPreservesKnownAppointmentFieldsAndUsesHumanForRisk(t *testing.T) {
	window := buildPreview(replyInput{Question: "周六下午能约拍吗？", Style: "concise", Scene: "photography"}, nil)
	if window.Status != "needs_confirmation" || !strings.Contains(window.Reply, "周六下午") ||
		!strings.Contains(window.Reply, "方便几点") || strings.Contains(window.Reply, "希望的日期") {
		t.Fatalf("preview lost known details: %+v", window)
	}
	risk := buildPreview(replyInput{Question: "拍摄预约后收到邮件要发银行卡照片，这是真的吗？", Style: "concise"}, nil)
	if risk.Status != "handoff" || strings.Contains(risk.Reply, "银行卡") {
		t.Fatalf("preview must defer suspicious requests: %+v", risk)
	}
}
