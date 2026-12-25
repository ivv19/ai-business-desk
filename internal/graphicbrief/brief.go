// Package graphicbrief proposes editable copy for the owner's newest image layout.
package graphicbrief

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"pet-grooming-agent/internal/model"
)

type input struct {
	Brief string `json:"brief"`
	Goal  string `json:"goal"`
}

// ModelTimeout bounds an interactive suggestion, including provider errors.
const ModelTimeout = 8 * time.Second

type output struct {
	Title      string   `json:"title"`
	Subtitle   string   `json:"subtitle"`
	Caption    string   `json:"caption"`
	Goal       string   `json:"goal"`
	StyleTerms []string `json:"style_terms"`
	Mode       string   `json:"mode"`
}

type goalCopy struct {
	title, subtitle, caption, subjectTitle string
}

var goals = map[string]goalCopy{
	"inquiry": {"先看看怎么选", "从你最在意的细节开始", "感兴趣的话，可以先说说你想要什么、希望什么时候安排。我帮你核对适合的方案。", "%s怎么选"},
	"visit":   {"有空来看看", "先看一眼现场的细节", "想来看看，可以先问一下营业时间和到店方式。", "%s，到店前先看看"},
	"save":    {"留着下次参考", "把值得留意的细节放在一起", "先收藏。下次比较时，可以回来看这些细节。", "%s，值得留意的细节"},
	"buy":     {"把细节看清楚", "想清楚怎么用，再选你喜欢的", "如果你在比较款式，可以说说使用场景，我帮你核对适合的规格和购买方式。", "%s，先看细节"},
}

// Register attaches the private briefing endpoint. A nil provider uses the
// same deterministic fallback as a timed-out or invalid model response.
func Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc, provider *model.Client) {
	mux.HandleFunc("POST /api/owner/graphic/brief", owner(func(w http.ResponseWriter, r *http.Request) {
		var query input
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&query) != nil || decoder.Decode(new(any)) != io.EOF {
			write(w, http.StatusBadRequest, map[string]string{"error": "请填写有效的图文简述。"})
			return
		}
		query.Brief = strings.TrimSpace(query.Brief)
		if query.Goal == "" {
			query.Goal = "inquiry"
		}
		copy, valid := goals[query.Goal]
		if !valid || !utf8.ValidString(query.Brief) || utf8.RuneCountInString(query.Brief) > 500 || strings.ContainsFunc(query.Brief, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		}) {
			write(w, http.StatusBadRequest, map[string]string{"error": "请确认图文目的，简述最多 500 字。"})
			return
		}
		result := output{
			Title: copy.title, Subtitle: copy.subtitle, Caption: copy.caption,
			Goal: query.Goal, Mode: "local", StyleTerms: localStyle(query.Brief),
		}
		subject := localSubject(query.Brief)
		if provider != nil && query.Brief != "" {
			ctx, cancel := context.WithTimeout(r.Context(), ModelTimeout)
			intent, err := provider.ExtractGraphicIntent(ctx, query.Brief, query.Goal)
			cancel()
			if err == nil {
				result.Mode = "model"
				if intent.Subject != "" {
					subject = intent.Subject
				}
				if len(intent.StyleTerms) > 0 {
					result.StyleTerms = intent.StyleTerms
				}
			}
		}
		if subject != "" {
			result.Title = strings.Replace(copy.subjectTitle, "%s", subject, 1)
		}
		write(w, http.StatusOK, result)
	}))
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func localSubject(brief string) string {
	for _, subject := range []string{
		"小户型收纳", "外景写真", "周末约拍", "设备维修", "宠物寄养", "手作器皿", "空间改造", "婚礼跟拍",
		"鲜花布置", "手冲咖啡", "甜品", "咖啡", "餐厅", "餐饮", "收纳", "约拍", "写真", "摄影", "民宿", "烘焙", "茶饮", "手作", "画室", "维修",
	} {
		if strings.Contains(brief, subject) {
			return subject
		}
	}
	return ""
}

func localStyle(brief string) []string {
	styles := []struct {
		name string
		cues []string
	}{
		{"留白画册", []string{"留白", "高雅", "优雅", "克制", "画册", "简约"}},
		{"暖调纪实", []string{"温暖", "温馨", "纪实", "治愈", "柔和"}},
		{"细节特写", []string{"细节", "特写", "质感", "工艺"}},
		{"步骤清单", []string{"步骤", "教程", "攻略", "清单"}},
		{"前后对照", []string{"前后", "对比", "改造"}},
		{"组图展示", []string{"组图", "作品集", "多角度"}},
	}
	terms := make([]string, 0, 2)
	for _, style := range styles {
		for _, cue := range style.cues {
			if strings.Contains(brief, cue) {
				terms = append(terms, style.name)
				break
			}
		}
		if len(terms) == 2 {
			break
		}
	}
	return terms
}
