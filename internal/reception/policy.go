package reception

import (
	"slices"
	"strings"
	"unicode/utf8"

	"pet-grooming-agent/internal/knowledge"
)

func policyLabel(text string) string {
	return strings.TrimSpace(strings.Trim(strings.ToLower(strings.TrimSpace(text)), "「」『』《》“”\""))
}

func policyQuestionLabels(message string) []string {
	text := strings.Trim(strings.TrimSpace(message), "？?。！!")
	for _, greeting := range []string{"您好，", "你好，"} {
		if rest, found := strings.CutPrefix(text, greeting); found {
			text = strings.TrimSpace(rest)
			break
		}
	}
	for _, prefix := range []string{"想问一下", "想了解一下", "能介绍一下", "请问一下", "请问", "想问", "想了解", "能介绍"} {
		if rest, found := strings.CutPrefix(text, prefix); found {
			text = strings.TrimLeft(rest, " \t：:")
			break
		}
	}
	labels := []string{policyLabel(text)}
	for _, suffix := range []string{"有什么规定", "是怎么规定的", "怎么规定的", "是怎样的", "是什么", "是多久", "怎么样", "如何规定", "怎么规定", "多久"} {
		if label, found := strings.CutSuffix(text, suffix); found {
			return append(labels, policyLabel(label))
		}
	}
	return labels
}

func asksAboutPolicy(message, title string) bool {
	for _, clause := range strings.FieldsFunc(message, func(r rune) bool {
		return strings.ContainsRune("，,。；;！!\n", r)
	}) {
		if !strings.Contains(clause, title) || includes(clause, "改为", "改成", "修改规则", "换成", "取消这条", "删除") {
			continue
		}
		if includes(clause, "想问", "只问", "请问", "想核对", "请确认", "吗", "怎么", "多少", "多久", "是不是", "是否", "？", "?") {
			return true
		}
	}
	// A question about inconsistent promotion terms may refer to the activity
	// by service name. Keep this fallback away from ordinary service mentions.
	if strings.HasSuffix(title, "优惠") && includes(message, "按哪条", "哪一条为准", "哪个说法", "哪个页面为准") {
		activity := strings.TrimSuffix(title, "优惠")
		return utf8.RuneCountInString(activity) >= 4 && strings.Contains(message, activity)
	}
	return false
}

// PolicyKeys only selects record IDs. Callers still decide how to handle
// conflicting versions and where to display each reference.
func PolicyKeys(message string, facts []knowledge.Fact) []string {
	message = strings.ToLower(message)
	labels := policyQuestionLabels(message)
	var keys []string
	for _, fact := range facts {
		if fact.Kind != "policy" || fact.Key == "" || strings.TrimSpace(fact.Text) == "" || slices.Contains(keys, fact.Key) {
			continue
		}
		title := policyLabel(fact.Title)
		if slices.Contains(labels, policyLabel(fact.Key)) || title != "" && slices.Contains(labels, title) ||
			utf8.RuneCountInString(title) >= 3 && asksAboutPolicy(message, title) {
			keys = append(keys, fact.Key)
		}
	}
	return keys
}
