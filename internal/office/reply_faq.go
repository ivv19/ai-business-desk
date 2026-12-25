package office

import "pet-grooming-agent/internal/knowledge"

func (b *replyBuilder) addFAQ(keys []string, facts []knowledge.Fact) {
	if len(keys) == 0 {
		return
	}

	const missing = "这项说明我先请负责人核对，再回复您。"
	if len(keys) == 1 {
		b.addPolicy(keys[0], missing, facts)
		return
	}

	b.require("faq", "handoff", missing)
	for _, key := range keys {
		for _, fact := range matchingFacts(facts, "policy", key, "") {
			b.cite(fact)
		}
	}
}
