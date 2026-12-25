package knowledge

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"pet-grooming-agent/internal/retrieval"
)

type searchInput struct {
	Question string `json:"question"`
	Semantic bool   `json:"semantic"`
}

type searchResult struct {
	Status  string `json:"status"`
	Method  string `json:"method"`
	Message string `json:"message"`
	Fact    *Fact  `json:"fact,omitempty"`
}

func (l *Library) SetRetrieval(client *retrieval.Client) {
	l.retrieval = client
}

func (l *Library) search(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	decoder.DisallowUnknownFields()
	var input searchInput
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		replyError(w, &problem{http.StatusBadRequest, "invalid_query", "请填写要查的政策问题。"})
		return
	}
	input.Question = strings.TrimSpace(input.Question)
	if input.Question == "" || utf8.RuneCountInString(input.Question) > 240 {
		replyError(w, &problem{http.StatusBadRequest, "invalid_query", "请将问题控制在 1 至 240 字。"})
		return
	}
	facts, err := Load(r.Context(), l.pool, l.scope)
	if err != nil {
		replyError(w, err)
		return
	}
	policies := make(map[string][]Fact)
	for _, fact := range facts {
		if fact.Kind == "policy" {
			policies[fact.Key] = append(policies[fact.Key], fact)
		}
	}
	exact := exactPolicyKeys(input.Question, facts)
	if len(exact) > 1 {
		reply(w, 200, searchResult{"conflict", "exact", "问题命中了多个政策，请按一个标题查询。", nil})
		return
	}
	for key := range exact {
		result := policyAnswer(policies[key], "exact")
		reply(w, 200, result)
		return
	}
	if !input.Semantic || l.retrieval == nil {
		reply(w, 200, searchResult{"missing", "exact", "当前未按标题或编号找到可引用的已发布政策。", nil})
		return
	}
	candidates := make([]retrieval.Candidate, 0)
	seen := make(map[string]bool)
	for _, fact := range facts {
		if fact.Kind != "policy" || seen[fact.Key] {
			continue
		}
		seen[fact.Key] = true
		candidates = append(candidates, retrieval.Candidate{ID: fact.Key, Title: fact.Title, Text: fact.Text})
	}
	match, ok, err := l.retrieval.Match(r.Context(), input.Question, candidates)
	if err != nil || !ok || len(policies[match.ID]) == 0 {
		reply(w, 200, searchResult{"missing", "semantic", "语义检索没有返回足以引用的依据。", nil})
		return
	}
	reply(w, 200, policyAnswer(policies[match.ID], "semantic"))
}

func exactPolicyKeys(question string, facts []Fact) map[string]bool {
	matches := make(map[string]bool)
	question = strings.ToLower(strings.Trim(question, " ?？。！"))
	for _, fact := range facts {
		if fact.Kind != "policy" {
			continue
		}
		title := strings.ToLower(fact.Title)
		if question == fact.Key || question == title || utf8.RuneCountInString(title) > 1 && strings.Contains(question, title) {
			matches[fact.Key] = true
		}
	}
	return matches
}

func policyAnswer(facts []Fact, method string) searchResult {
	first := facts[0]
	for _, fact := range facts[1:] {
		if fact.Title != first.Title || fact.Text != first.Text {
			return searchResult{"conflict", method, "该政策有两个已发布版本的说明，请经营者核对。", nil}
		}
	}
	return searchResult{"found", method, "找到一条可引用的已发布依据。", &first}
}
