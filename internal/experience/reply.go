package experience

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/reception"
)

// Service previews responses using published, externally visible knowledge.
type Service struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func (s *Service) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /api/owner/experience/reply", owner(s.previewReply))
}

type replyInput struct {
	Question string `json:"question"`
	Style    string `json:"style"`
	Scene    string `json:"scene,omitempty"`
}

type reference struct {
	Title    string `json:"title"`
	Filename string `json:"filename"`
	Page     int    `json:"page,omitempty"`
	Sheet    string `json:"sheet,omitempty"`
	Line     int    `json:"line,omitempty"`
	Version  int    `json:"version"`
}

type replyPreview struct {
	Reply       string      `json:"reply"`
	Status      string      `json:"status"`
	References  []reference `json:"references"`
	Explanation string      `json:"explanation"`
}

func write(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Service) previewReply(w http.ResponseWriter, r *http.Request) {
	var input replyInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		write(w, http.StatusBadRequest, map[string]string{"error": "请填写要试回的客户问题。"})
		return
	}
	input.Question, input.Scene = strings.TrimSpace(input.Question), strings.TrimSpace(input.Scene)
	if input.Question == "" || utf8.RuneCountInString(input.Question) > 600 ||
		strings.ContainsRune(input.Question, 0) || utf8.RuneCountInString(input.Scene) > 60 {
		write(w, http.StatusBadRequest, map[string]string{"error": "客户问题请填写 1 至 600 字。"})
		return
	}
	switch input.Style {
	case "warm", "concise", "professional":
	default:
		write(w, http.StatusBadRequest, map[string]string{"error": "请选择一种回复风格。"})
		return
	}
	facts, err := knowledge.Load(r.Context(), s.pool, knowledge.DefaultScope)
	if err != nil {
		slog.Error("reply preview could not read published knowledge", "error", err)
		write(w, http.StatusServiceUnavailable, map[string]string{"error": "知识库暂时无法读取，请稍后重试。"})
		return
	}
	write(w, http.StatusOK, buildPreview(input, facts))
}

func includes(question string, terms ...string) bool {
	for _, term := range terms {
		if term != "" && strings.Contains(question, term) {
			return true
		}
	}
	return false
}

func mentions(question string, f knowledge.Fact) bool {
	title := strings.ToLower(strings.TrimSpace(f.Title))
	return utf8.RuneCountInString(title) > 1 && includes(question, title) ||
		strings.Trim(question, "？?。！ ") == f.Key
}

func samePolicyOrPackage(a, b knowledge.Fact) bool {
	return a.Kind == b.Kind && (a.Key == b.Key || a.Title == b.Title)
}

func consistent(a, b knowledge.Fact) bool {
	return a.Text == b.Text && a.PriceMinor == b.PriceMinor && a.Applicability == b.Applicability
}

func referenceFor(f knowledge.Fact) reference {
	return reference{Title: f.Title, Filename: f.Filename, Page: f.Page, Sheet: f.Sheet, Line: f.Line, Version: f.Version}
}

func yuan(minor int64) string {
	if minor%100 == 0 {
		return fmt.Sprintf("%d 元", minor/100)
	}
	return fmt.Sprintf("%d.%02d 元", minor/100, minor%100)
}

// TrialReply keeps onboarding photo questions on the same path as an owner's
// single-message preview. Only published public facts may be supplied here.
func TrialReply(question string, facts []knowledge.Fact) string {
	return buildPreview(replyInput{Question: question, Style: "concise", Scene: "photography"}, facts).Reply
}

func buildPreview(input replyInput, facts []knowledge.Fact) replyPreview {
	question := strings.ToLower(input.Question)
	if reception.StopsContact(question) {
		return replyPreview{Status: "no_reply", References: []reference{}, Explanation: "客户已要求停止联系，不生成回复。"}
	}
	if reception.RestrictedRequest(question) || reception.RequiresHuman(question) {
		return replyPreview{
			Status: "handoff", References: []reference{},
			Reply: "我先请负责人核实这件事。", Explanation: "请由经营者处理这条咨询。",
		}
	}
	photo := reception.PhotoConsultation(question, nil)
	topics := make(map[string]bool)
	if photo.Policy != "" {
		topics[photo.Policy] = true
	}
	if reception.AsksAboutRawFiles(question) {
		topics["raw-photos"] = true
	}
	if reception.Reschedules(question) && !reception.ChangesInquiryTime(question) {
		topics["reschedule"] = true
	}
	for _, key := range reception.PolicyKeys(question, facts) {
		topics[key] = true
	}
	price := reception.AsksPrice(question)
	slot := reception.AsksForAppointment(question)
	matchedPrice := false
	out := replyPreview{Status: "grounded", References: []reference{}}
	var lines []string
	if len(photo.Lines) > 0 {
		lines = append(lines, strings.Join(photo.Lines, ""))
	}
	seen := make(map[int]bool)
	for index, fact := range facts {
		if seen[index] {
			continue
		}
		if (fact.Kind != "policy" || !topics[fact.Key]) &&
			(fact.Kind != "package" || !price || !mentions(question, fact) && !reception.MentionsPackage(question, fact.Title)) {
			continue
		}
		matchedPrice = matchedPrice || fact.Kind == "package"
		conflict := false
		for other, candidate := range facts {
			if !samePolicyOrPackage(fact, candidate) {
				continue
			}
			delete(topics, candidate.Key)
			seen[other] = true
			if !consistent(fact, candidate) {
				conflict = true
			}
		}
		if conflict {
			out.Status = "conflict"
			lines = append(lines, "关于"+fact.Title+"，我先请负责人核对现行说明，再给您准确答复。")
			for _, candidate := range facts {
				if samePolicyOrPackage(fact, candidate) {
					out.References = append(out.References, referenceFor(candidate))
				}
			}
			continue
		}
		out.References = append(out.References, referenceFor(fact))
		if reception.RestrictedRequest(fact.Title+" "+fact.Text+" "+fact.Applicability) || fact.Kind == "package" && fact.Applicability == "" {
			out.Status = "handoff"
			lines = append(lines, "这项资料需要经营者核对后回复。")
			continue
		}
		if fact.Kind == "package" {
			lines = append(lines, fmt.Sprintf("%s参考价是 %s（%s）。", fact.Title, yuan(fact.PriceMinor), fact.Applicability))
			lines = append(lines, "我再帮您确认这次是否适用和实际报价。")
		} else {
			lines = append(lines, fact.Text)
		}
	}
	if topics["raw-photos"] {
		lines = append(lines, "原片怎么交付，我先请负责人确认后回复您。")
	}
	if topics["reschedule"] {
		lines = append(lines, "改期规则需要经营者确认。")
	}
	if topics[photo.Policy] {
		lines = append(lines, photo.PolicyFallback)
	}
	if price && !matchedPrice && len(out.References) == 0 && !photo.Budget && photo.Policy == "" {
		lines = append(lines, "您可以告诉我这次具体要什么服务，我帮您核对适用套餐和实际报价。")
	}
	if slot {
		requested := reception.AppointmentFrom(question)
		lines = append(lines, requested.PendingReply("这段时间还没确定能不能约。"))
	} else if photo.Question != "" && out.Status == "grounded" && (photo.Policy == "" || topics[photo.Policy]) {
		lines = append(lines, photo.Question)
	}
	if len(lines) == 0 && !photo.Delivery && reception.AsksDeliveryTime(question) {
		return replyPreview{Reply: "成片什么时候能拿到，我先请负责人核对这次的交付时间。", Status: "handoff", References: []reference{},
			Explanation: "已记录交付时间的疑问，需由经营者核对。"}
	}
	if len(lines) == 0 {
		out.Status = "needs_confirmation"
		lines = append(lines, clarification(input.Scene))
	}
	switch {
	case out.Status == "conflict":
		out.Explanation = "同一项业务资料有不同说法。请先在知识库核对现行规则。"
	case out.Status == "handoff":
		out.Explanation = "请由经营者核对资料后处理这条咨询。"
	case out.Status == "needs_confirmation" || price || slot || photo.Budget || photo.Delivery || len(topics) > 0:
		out.Status = "needs_confirmation"
		out.Explanation = "草稿已标出需要进一步确认的事项。"
	case len(out.References) == 0:
		out.Status = "suggestion"
		out.Explanation = "这是根据客户描述给出的建议，未引用店铺资料。"
	default:
		out.Explanation = "草稿引用了知识库中已发布、允许对外使用的资料。"
	}
	out.Reply = strings.Join(lines, "\n")
	if len(photo.Lines) == 0 && photo.Policy == "" {
		switch input.Style {
		case "warm":
			if out.Status == "grounded" && reception.AsksAboutRawFiles(question) {
				out.Reply = "原片这边，" + out.Reply
			}
		case "professional":
			out.Reply = "您好，" + out.Reply
		}
	}
	return out
}

func clarification(scene string) string {
	switch scene {
	case "photography":
		return "你这次想拍什么样的照片？有喜欢的参考图也可以发来看看。"
	case "education":
		return "您方便说一下想了解的课程、目前的基础和希望开始的时间吗？我帮您确认合适的安排。"
	case "retail":
		return "您方便发一下商品名称、数量或款式吗？我帮您把具体信息核对清楚。"
	default:
		return "您方便说一下想了解哪项服务、希望解决什么问题吗？我帮您把具体信息核对清楚。"
	}
}
