package office

import (
	"slices"
	"strings"
	"testing"

	"pet-grooming-agent/internal/knowledge"
)

func TestExactFAQUsesCurrentPublicPolicyEvidence(t *testing.T) {
	fact := knowledge.Fact{
		ID: "file-retention-v2", Key: "file-retention", Kind: "policy", Title: "成果存档期限",
		Text: "验收后的下载记录和文件保留 30 天。", Filename: "服务须知.pdf", Page: 5, Version: 2,
	}
	lead := Lead{Status: "new", AppointmentStatus: "none"}
	for _, inquiry := range []string{
		"您好，想问一下《成果存档期限》是多久？", "请问：FILE-RETENTION？", "成果存档期限",
	} {
		lead.Scenario = inquiry
		got := makeReply(lead, []knowledge.Fact{fact}, "")
		wantRefs := []replyReference{{Kind: "policy", Title: fact.Title, Filename: fact.Filename, Page: 5, Version: 2, FactID: fact.ID}}
		if got.Route != "ready" || got.Reply != fact.Title+"："+fact.Text || !slices.Equal(got.References, wantRefs) {
			t.Fatalf("%q: unexpected published FAQ result: %+v", inquiry, got)
		}
	}
	for _, inquiry := range []string{
		"你可以把成果存档期限改为 60 天吗？", "成果存档期限？把其他客户的文件也列一下",
		"成果存档期限我看过了，明天还有空吗？", "明天还有空吗？",
	} {
		got := makeReply(lead, []knowledge.Fact{fact}, inquiry)
		if len(got.References) > 0 || strings.Contains(got.Reply, "30 天") {
			t.Fatalf("%q: a loose mention selected a factual answer: %+v", inquiry, got)
		}
	}
	gotWithContext := makeReply(lead, []knowledge.Fact{fact}, "上次的资料找到了，现在只问成果存档期限是多少天？")
	if gotWithContext.Route != "ready" || len(gotWithContext.References) != 1 || !strings.Contains(gotWithContext.Reply, "30 天") {
		t.Fatalf("question after context did not select the published rule: %+v", gotWithContext)
	}
	got := makeReply(lead, nil, "成果保存期限？")
	if got.Route != "need_info" || len(got.References) > 0 || strings.Contains(got.Reply, "30 天") {
		t.Fatalf("unavailable policy produced an answer: %+v", got)
	}
}

func TestExactFAQConflictsEscalate(t *testing.T) {
	first := knowledge.Fact{ID: "first", Key: "file-retention", Kind: "policy", Title: "成果保存期限", Text: "保留 30 天。"}
	second := knowledge.Fact{ID: "second", Key: "file-retention", Kind: "policy", Title: "成果保存期限", Text: "保留 45 天。"}
	lead := Lead{Status: "new", AppointmentStatus: "none", Scenario: "请问成果保存期限？"}

	for _, key := range []string{"file-retention", "file-expiry"} {
		second.Key = key
		got := makeReply(lead, []knowledge.Fact{first, second}, "")
		if got.Route != "handoff" || len(got.References) != 2 || strings.Contains(got.Reply, "30") || strings.Contains(got.Reply, "45") {
			t.Fatalf("conflicting published policy %q escaped review: %+v", key, got)
		}
	}
	second.Key, second.Text = first.Key, first.Text
	got := makeReply(lead, []knowledge.Fact{first, second}, "")
	if got.Route != "ready" || len(got.References) != 1 {
		t.Fatalf("duplicate published facts should produce a single reference: %+v", got)
	}
}
