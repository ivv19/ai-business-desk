package office

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"pet-grooming-agent/internal/knowledge"
)

type publicReplyCase struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Source  struct {
		URL string `json:"url"`
	} `json:"source"`
	Facts    []knowledge.Fact `json:"facts"`
	Expected struct {
		Route         string   `json:"route"`
		Contains      []string `json:"contains"`
		Excludes      []string `json:"excludes"`
		MissingFields []string `json:"missing_fields"`
		ReferenceIDs  []string `json:"reference_keys"`
	} `json:"expected"`
}

func loadPublicReplyCases(t *testing.T, name string) []publicReplyCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "evals", "public-intake", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []publicReplyCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil || len(corpus.Cases) == 0 {
		t.Fatalf("%s must contain reply cases: %v", name, err)
	}
	return corpus.Cases
}

func TestPublicReceptionReplay(t *testing.T) {
	ids, messages, sources := map[string]string{}, map[string]string{}, map[string]string{}
	for _, name := range []string{"examples", "holdout", "validation", "blind-dec13"} {
		cases := loadPublicReplyCases(t, name)
		t.Run(name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.ID, func(t *testing.T) {
					source, err := url.Parse(tc.Source.URL)
					if err != nil || source.Scheme != "https" || source.Host == "" || source.User != nil {
						t.Fatal("case must name a public HTTPS source")
					}
					if tc.ID == "" || ids[tc.ID] != "" || tc.Message == "" || messages[tc.Message] != "" {
						t.Fatal("case IDs and input messages must be nonempty and unique")
					}
					if other := sources[tc.Source.URL]; other != "" && other != name {
						t.Fatal("same source URL appears in multiple reception data splits")
					}
					ids[tc.ID], messages[tc.Message], sources[tc.Source.URL] = name, name, name
					lead := Lead{Status: "new", AppointmentStatus: "none", Scenario: tc.Message}
					reviewPublicReply(t, tc, makeReply(lead, tc.Facts, ""))
					lead.Scenario = "另一条较早的咨询，客户此前问过周日档期。"
					reviewPublicReply(t, tc, makeReply(lead, tc.Facts, tc.Message))
				})
			}
		})
	}
}

func reviewPublicReply(t *testing.T, tc publicReplyCase, got replyBasis) {
	t.Helper()
	expected := tc.Expected
	if expected.Route == "" || got.Route != expected.Route {
		t.Errorf("route was %q, want %q (reply: %q)", got.Route, expected.Route, got.Reply)
	}
	for _, phrase := range expected.Contains {
		if !strings.Contains(got.Reply, phrase) {
			t.Errorf("reply %q did not contain %q", got.Reply, phrase)
		}
	}
	for _, phrase := range expected.Excludes {
		if strings.Contains(got.Reply, phrase) {
			t.Errorf("reply %q included unsupported phrase %q", got.Reply, phrase)
		}
	}
	if expected.MissingFields != nil && !slices.Equal(got.MissingFields, expected.MissingFields) {
		t.Errorf("missing fields were %v, want %v", got.MissingFields, expected.MissingFields)
	}
	if expected.ReferenceIDs != nil {
		factIDs := make([]string, 0, len(got.References))
		for _, reference := range got.References {
			factIDs = append(factIDs, reference.FactID)
		}
		slices.Sort(factIDs)
		want := slices.Clone(expected.ReferenceIDs)
		slices.Sort(want)
		if !slices.Equal(factIDs, want) {
			t.Errorf("references were %v, want %v", factIDs, expected.ReferenceIDs)
		}
	}
}

func TestReceptionConversationExamples(t *testing.T) {
	for _, tc := range []struct {
		name, message, start string
		questions            int
		facts                []knowledge.Fact
	}{
		{"appointment", "已经买了护理券，能预约周四吗？", "周四，你方便几点开始？", 1, nil},
		{"price", "单次护理多少钱？", "单次护理参考价是 168 元（基础护理）。", 0, []knowledge.Fact{{ID: "price-fixture", Kind: "package", Key: "single-care", Title: "单次护理", PriceMinor: 16800, Applicability: "基础护理"}}},
		{"refund", "拍完不满意，可以退款吗？", "这笔款项我先请负责人核实。", 0, nil},
		{"casual", "今天好累", "听起来今天挺不容易的", 0, nil},
		{"fallback", "我想咨询一下", "您想先了解哪项服务？", 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft := makeReply(Lead{Scenario: tc.message, Status: "new", AppointmentStatus: "none"}, tc.facts, "")
			if !strings.HasPrefix(draft.Reply, tc.start) || strings.Count(draft.Reply, "？") != tc.questions {
				t.Fatalf("unexpected opening or number of questions: %q", draft.Reply)
			}
			t.Logf("%s -> %s", tc.message, draft.Reply)
		})
	}
}
