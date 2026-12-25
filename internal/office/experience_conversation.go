package office

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/reception"
)

// Rehearsals use the inbox composer without a lead, a calendar lookup, or a send job.
func (a *App) previewConversation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Messages []string `json:"messages"`
		UseModel bool     `json:"use_model,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		respondError(w, err)
		return
	}
	if len(in.Messages) < 1 || len(in.Messages) > 12 {
		respondError(w, badInput("每次演练可以发 1 到 12 条消息。"))
		return
	}
	for i, m := range in.Messages {
		m = strings.TrimSpace(m)
		if m == "" || strings.ContainsRune(m, 0) || utf8.RuneCountInString(m) > 600 {
			respondError(w, badInput("每条客户消息请填 1 到 600 字。"))
			return
		}
		in.Messages[i] = m
	}
	facts, err := knowledge.Load(r.Context(), a.pool, knowledge.DefaultScope)
	if err != nil {
		respondError(w, err)
		return
	}
	answer := rehearse(in.Messages, facts)
	out := map[string]any{}
	if in.UseModel {
		text := in.Messages[len(in.Messages)-1]
		intent := &replyModelIntent{Status: "rule_only"}
		if answer.Route != "no_reply" && answer.Route != "handoff" && !replyCanUseRulesOnly(text) {
			var snapshot replyModelSnapshot
			if a.replyModel.LocalPhotoEnabled() && safePhotoQuestion(text) {
				snapshot.contextText = recentCreativeContext(in.Messages[:len(in.Messages)-1])
			}
			intent = a.extractIntent(r.Context(), text, snapshot.contextText)
			snapshot.Intent, snapshot.InputHash = intent, snapshot.hash(text)
			lead := Lead{Scenario: in.Messages[0], Status: "new", AppointmentStatus: "none", IsTest: true}
			if snapshot.suggestsRawFiles(lead, text) {
				answer = conversationReply(lead, facts, text, in.Messages[:len(in.Messages)-1], true)
			}
			snapshot.assist(lead, text, &answer)
		}
		out["model_intent"] = intent
	}
	out["reply"], out["route"] = answer.Reply, answer.Route
	writeJSON(w, http.StatusOK, out)
}

func rehearse(messages []string, facts []knowledge.Fact) replyBasis {
	lead := Lead{Scenario: messages[0], Status: "new", AppointmentStatus: "none", IsTest: true}
	if len(messages) == 1 {
		return makeReply(lead, facts, "")
	}
	history := messages[:len(messages)-1]
	for _, m := range history {
		if reception.StopsContact(m) {
			return replyBasis{Route: "no_reply"}
		}
	}
	return conversationReply(lead, facts, messages[len(messages)-1], history, false)
}
