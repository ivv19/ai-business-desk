// Package graphicflow supplies the design recipes and reference evidence used by the graphic creator.
package graphicflow

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const route = "/api/owner/graphic/"

type recipe struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Format      string `json:"format"`
	Recipe      string `json:"recipe"`
	Font        string `json:"font"`
	SourceURL   string `json:"source_url,omitempty"`
	SourceKind  string `json:"source_kind"`
	Evidence    string `json:"evidence,omitempty"`
	ObservedAt  string `json:"observed_at,omitempty"`
}

type catalogEntry struct {
	key, title, description, font, source string
	goals, cues                           []string
	preferredPhotos                       int
}

const (
	gridSource  = "https://www.canva.com/features/design-grid/"
	maskSource  = "https://helpx.adobe.com/illustrator/desktop/manage-objects/edit-objects/hide-parts-of-objects-with-clipping-masks.html"
	sliceSource = "https://helpx.adobe.com/photoshop/desktop/save-and-export/save-files/create-slices-in-photoshop.html"
	typeSource  = "https://www.w3.org/TR/clreq/"
)

var catalog = map[string]catalogEntry{
	"editorial":     {"editorial", "杂志留白", "给照片和标题各留一个呼吸区，保留主体全貌。", "serif", typeSource, []string{"visit", "inquiry"}, []string{"高雅", "克制", "留白", "杂志", "雅致", "温柔", "editorial", "white space", "negative space"}, 1},
	"hero":          {"hero", "大图带标题", "用一张清楚的主图做视觉中心，标题压短。", "sans", gridSource, []string{"inquiry", "buy"}, []string{"封面", "写真", "外景", "主图", "作品", "hero image", "cover photo"}, 1},
	"split":         {"split", "双图对照", "把两张图并排，也能用同一张高清照片做整体和局部。", "sans", gridSource, []string{"buy", "save"}, []string{"对照", "对比", "前后", "并排", "左右", "split", "side by side", "comparison"}, 2},
	"diagonal":      {"diagonal", "斜切拼贴", "用斜线引导视线，避开人脸、商品标志和重要文字。", "sans", maskSource, []string{"inquiry"}, []string{"斜切", "对角", "几何", "异形", "diagonal", "clipping mask", "剪切蒙版"}, 2},
	"contact":       {"contact", "照片小画廊", "按等宽图框排照片，每个图框单独找焦点。", "sans", gridSource, []string{"save"}, []string{"网格", "九宫格", "拼贴", "拼图", "画廊", "collage", "photo grid", "contact sheet"}, 3},
	"detail":        {"detail", "主图加细节", "整体照带两张细节；高清单图也可以取出局部。", "serif", gridSource, []string{"buy", "visit"}, []string{"细节", "纹理", "近景", "菜品", "工艺", "材质", "特写", "detail shot", "close-up"}, 3},
	"strip-gallery": {"strip-gallery", "连起来看全景", "把画面连成一幅再等宽切页，重要内容避开接缝。", "sans", sliceSource, []string{"visit"}, []string{"全景", "长图", "切页", "导线", "panorama", "slice", "seamless"}, 1},
	"stack":         {"stack", "两张图上下排", "先看完整画面，再看同一主题的另一块；标题可竖排。", "vertical", gridSource, []string{"visit", "save"}, []string{"竖排", "上下", "纵向", "叠放", "vertical", "stacked"}, 2},
	"asym":          {"asym", "错位拼贴", "大图定主角，小图错开排，留出侧边标题位置。", "vertical", maskSource, []string{"inquiry", "buy"}, []string{"错位", "错落", "不对称", "拼接", "asymmetrical", "offset"}, 2},
	"postcard":      {"postcard", "明信片封面", "用有边缘留白的相框和短弧形标题做一张作品卡。", "arc", typeSource, []string{"visit"}, []string{"弧形", "复古", "明信片", "温暖", "postcard", "curved text", "type on a path"}, 1},
	"sequence":      {"sequence", "按步骤看", "按时间或操作顺序排图，每页用一句话解释。", "sans", gridSource, []string{"save"}, []string{"教程", "步骤", "流程", "制作", "过程", "tutorial", "step-by-step", "sequence"}, 2},
	"story":         {"story", "像翻一本小画册", "先讲一件最重要的事，再用后续页补全图和细节。", "serif", sliceSource, []string{"inquiry", "visit"}, []string{"故事", "系列", "翻页", "连贯", "画册", "story", "carousel"}, 2},
}

// Each format uses genuinely different geometry. See the matching composer recipe names.
var formatRecipes = map[string][]string{
	"cover":   {"hero", "editorial", "postcard", "detail", "stack", "asym"},
	"collage": {"split", "diagonal", "contact", "detail", "stack", "asym"},
	"pages":   {"story", "sequence", "editorial", "hero", "detail", "postcard"},
	"strip":   {"strip-gallery", "sequence", "story", "diagonal", "detail", "asym"},
}

type recipeResults struct {
	Items     []recipe `json:"items"`
	Exhausted bool     `json:"exhausted"`
	Status    string   `json:"status,omitempty"`
	Message   string   `json:"message,omitempty"`
}

// Register adds authenticated recipe, vision, and evidence search routes. A missing
// credential leaves the local library and descriptive image fallback available.
func Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc, deepseekKey string) {
	provider := &deepseek{
		key: strings.TrimSpace(deepseekKey),
		client: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	mux.HandleFunc("GET "+route+"recipes", owner(recipesHandler))
	mux.HandleFunc("POST "+route+"cover-plans", owner(coverPlansHandler))
	mux.HandleFunc("POST "+route+"analyze", owner(provider.analyzeHandler))
	mux.HandleFunc("POST "+route+"web-references", owner(provider.webHandler))
}

func recipesHandler(w http.ResponseWriter, request *http.Request) {
	values := request.URL.Query()
	count, err := strconv.Atoi(values.Get("count"))
	format, goal, brief := values.Get("format"), values.Get("goal"), strings.TrimSpace(values.Get("brief"))
	seen := values["seen"]
	if err != nil || !validDesign(format, count) || !validGoal(goal) || !boundedText(brief, 500) || !validSeen(seen) {
		write(w, http.StatusBadRequest, map[string]string{"error": "请检查图文形式、照片数量和创作要求。"})
		return
	}
	items := ranked(format, count, goal, brief, values.Get("preferred_recipe"))
	items = slices.DeleteFunc(items, func(item recipe) bool { return slices.Contains(seen, item.ID) })
	limit := min(3, len(items))
	write(w, http.StatusOK, recipeResults{Items: items[:limit], Exhausted: len(items) <= limit})
}

func validDesign(format string, count int) bool {
	return len(formatRecipes[format]) > 0 && count >= 1 && count <= 4
}

func validGoal(goal string) bool {
	return slices.Contains([]string{"", "visit", "inquiry", "buy", "save"}, goal)
}

func boundedText(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' })
}

func validSeen(seen []string) bool {
	if len(seen) > 60 {
		return false
	}
	for _, id := range seen {
		if len(id) == 0 || len(id) > 70 || strings.ContainsFunc(id, func(r rune) bool {
			return r != '-' && r != '_' && !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z')
		}) {
			return false
		}
	}
	return true
}

func ranked(format string, count int, goal, brief, preferred string) []recipe {
	type scored struct {
		item  recipe
		score int
	}
	var scoredEntries []scored
	brief = strings.ToLower(brief)
	for _, key := range formatRecipes[format] {
		entry := catalog[key]
		score := 0
		if key == preferred {
			score += 12
		}
		if slices.Contains(entry.goals, goal) {
			score += 2
		}
		if count >= entry.preferredPhotos {
			score += 1
		}
		for _, cue := range entry.cues {
			if strings.Contains(brief, cue) {
				score += 3
			}
		}
		card := recipe{ID: format + "-" + entry.key, Title: entry.title, Description: entry.description,
			Format: format, Recipe: entry.key, Font: entry.font, SourceURL: entry.source, SourceKind: "curated"}
		scoredEntries = append(scoredEntries, scored{item: card, score: score})
	}
	slices.SortStableFunc(scoredEntries, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	items := make([]recipe, 0, len(scoredEntries))
	for _, item := range scoredEntries {
		items = append(items, item.item)
	}
	return items
}

func read(w http.ResponseWriter, request *http.Request, limit int64, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, request.Body, limit))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && decoder.Decode(new(any)) == io.EOF
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
