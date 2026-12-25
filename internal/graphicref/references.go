// Package graphicref supplies editorial layouts and read-only image references.
package graphicref

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const commonsURL = "https://commons.wikimedia.org/w/api.php"

type reference struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Template    string `json:"template"`
	Description string `json:"description"`
	Reason      string `json:"reason"`
	SourceURL   string `json:"source_url"`
	Kind        string `json:"kind"`
	Usage       string `json:"usage"`
}

type result struct {
	Items  []reference `json:"items"`
	Status string      `json:"status"`
	Error  string      `json:"error,omitempty"`
}

type layout struct {
	key, title, description, reason string
	goals, cues                     []string
}

var layouts = []layout{
	{"full", "一张主图就让人看懂", "封面选一张清楚的原片，标题放到留白区，内页用另一张角度展示效果。", "适合已有作品或商品主图，想让读者先看清效果。", []string{"inquiry", "buy"}, []string{"约拍", "作品", "写真", "画像", "产品", "拍照", "样片", "portfolio"}},
	{"margin", "留白画册", "用宽留白隔开主图和短标题，展示一个具体的空间或画面细节。照片主体完整摆放。", "适合展示环境、气氛或质感，标题与原图各留位置。", []string{"visit"}, []string{"高雅", "简洁", "留白", "杂志", "空间", "门店", "餐厅", "餐饮", "安静", "环境", "雅致", "温柔", "interior", "minimal"}},
	{"detail", "先看主体，再看细节", "封面用能看清整体的照片，内页把主图与细节分成两个图区，再填一条已经核实的卖点。", "适合手里有全貌和近照，想让读者看清差异。", []string{"buy"}, []string{"近照", "细节", "新品", "材料", "材质", "质感", "手作", "商品", "特写", "detail"}},
	{"sequence", "按顺序看过程", "每页只讲一个动作。用按时间或步骤排列的照片，配一行短说明。", "适合展示制作过程、服务流程或体验顺序。", []string{"save", "visit"}, []string{"制作", "流程", "过程", "体验", "动线", "一天", "步骤", "process"}},
	{"compare", "把两种情况摆在一起", "用位置一致的两张图对比；标题说明比较对象，图片下方分别写明情况。", "适合有可对比的两张实拍，比如同一对象的处理前后。", []string{"inquiry", "buy"}, []string{"对比", "前后", "维修", "修复", "清洁", "改造", "两种", "compare"}},
	{"guide", "一页回答一个问题", "封面用一个具体问题吸引阅读，内页用照片和简明文字说明一项可采取的动作。", "适合教程、清单和容易收藏的干货内容。", []string{"save", "inquiry"}, []string{"指南", "清单", "攻略", "方法", "收藏", "怎么", "教程", "guide"}},
}

var styleLayouts = map[string]string{
	"留白画册": "margin", "暖调纪实": "margin", "细节特写": "detail",
	"步骤清单": "sequence", "前后对照": "compare", "组图展示": "full",
}

func Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	client := &http.Client{
		Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	mux.HandleFunc("GET /api/owner/graphic/references", owner(curated))
	mux.HandleFunc("GET /api/owner/graphic/reference-search", owner(searchHandler(client)))
}

func curated(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	brief := strings.TrimSpace(params.Get("brief"))
	goal := params.Get("goal")
	if !validGoal(goal) || utf8.RuneCountInString(brief) > 500 {
		write(w, http.StatusBadRequest, result{Items: []reference{}, Status: "invalid", Error: "请核对图文目标，说明请控制在 500 字以内。"})
		return
	}
	ranked := rank(brief, goal, params["style"])
	items := make([]reference, 0, 3)
	for _, item := range ranked[:3] {
		items = append(items, reference{
			ID: item.key, Title: item.title, Template: item.key, Description: item.description,
			Reason: item.reason, Kind: "curated", Usage: "structure_only",
		})
	}
	write(w, http.StatusOK, result{Items: items, Status: "ready"})
}

func validGoal(goal string) bool {
	return slices.Contains([]string{"", "inquiry", "visit", "save", "buy"}, goal)
}

func rank(brief, goal string, styles []string) []layout {
	brief = strings.ToLower(brief)
	preferred := make(map[string]int, 2)
	for index, style := range styles[:min(len(styles), 2)] {
		if key := styleLayouts[style]; key != "" && preferred[key] == 0 {
			preferred[key] = 12 - index*4
		}
	}
	type scored struct {
		layout
		score int
	}
	entries := make([]scored, 0, len(layouts))
	for _, candidate := range layouts {
		cueScore := 0
		for _, cue := range candidate.cues {
			if strings.Contains(brief, cue) {
				cueScore += 3
			}
		}
		score := min(cueScore, 9) + preferred[candidate.key]
		if slices.Contains(candidate.goals, goal) {
			score += 2
		}
		entries = append(entries, scored{candidate, score})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].score > entries[j].score })
	ranked := make([]layout, 0, len(entries))
	for _, item := range entries {
		ranked = append(ranked, item.layout)
	}
	return ranked
}

func searchHandler(client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := cleanQuery(r.URL.Query().Get("q"))
		goal := r.URL.Query().Get("goal")
		if query == "" || utf8.RuneCountInString(query) > 100 || !validGoal(goal) {
			write(w, http.StatusBadRequest, result{Items: []reference{}, Status: "invalid", Error: "请输入不超过 100 字的参考关键词。"})
			return
		}
		items, err := searchCommons(r.Context(), client, query, rank(query, goal, nil)[0].key)
		if err != nil {
			write(w, http.StatusOK, result{Items: []reference{}, Status: "unavailable"})
			return
		}
		status := "ready"
		if len(items) == 0 {
			status = "empty"
		}
		write(w, http.StatusOK, result{Items: items, Status: status})
	}
}

func cleanQuery(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return ' '
	}, raw)
	return strings.Join(strings.Fields(cleaned), " ")
}

type commonsImage struct {
	SourceURL string `json:"descriptionurl"`
	Type      string `json:"mime"`
	Metadata  map[string]struct {
		Value string `json:"value"`
	} `json:"extmetadata"`
}

type commonsPage struct {
	ID        int            `json:"pageid"`
	Namespace int            `json:"ns"`
	Index     int            `json:"index"`
	Title     string         `json:"title"`
	Images    []commonsImage `json:"imageinfo"`
}

func searchCommons(ctx context.Context, client *http.Client, query, template string) ([]reference, error) {
	params := url.Values{
		"action": {"query"}, "format": {"json"}, "formatversion": {"2"}, "generator": {"search"},
		"gsrsearch": {query + " filetype:bitmap"}, "gsrnamespace": {"6"}, "gsrlimit": {"6"},
		"prop": {"imageinfo"}, "iiprop": {"url|mime|extmetadata"}, "iiextmetadatafilter": {"LicenseShortName"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, commonsURL+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BusinessDesk-Visual-Reference/0.1")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("commons status %d", resp.StatusCode)
	}
	var decoded struct {
		Error json.RawMessage `json:"error"`
		Query struct {
			Pages []commonsPage `json:"pages"`
		} `json:"query"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&decoded); err != nil {
		return nil, err
	}
	if len(decoded.Error) > 0 {
		return nil, fmt.Errorf("commons returned an API error")
	}
	pages := decoded.Query.Pages
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].Index < pages[j].Index })
	items := make([]reference, 0, 3)
	for _, page := range pages {
		item, ok := commonsReference(page, template)
		if ok {
			items = append(items, item)
		}
		if len(items) == 3 {
			break
		}
	}
	return items, nil
}

func commonsReference(page commonsPage, template string) (reference, bool) {
	if page.Namespace != 6 || page.ID <= 0 || len(page.Images) == 0 {
		return reference{}, false
	}
	image := page.Images[0]
	if !slices.Contains([]string{"image/jpeg", "image/png", "image/webp"}, image.Type) {
		return reference{}, false
	}
	source, err := url.Parse(image.SourceURL)
	if err != nil || source.Scheme != "https" || source.Host != "commons.wikimedia.org" || source.User != nil || !strings.HasPrefix(source.Path, "/wiki/File:") {
		return reference{}, false
	}
	source.RawQuery, source.Fragment, source.RawFragment = "", "", ""
	title := strings.ReplaceAll(strings.TrimPrefix(page.Title, "File:"), "_", " ")
	if extension := strings.LastIndexByte(title, '.'); extension > 0 {
		title = title[:extension]
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return reference{}, false
	}
	if chars := []rune(title); len(chars) > 96 {
		title = string(chars[:96]) + "…"
	}
	description := "Wikimedia Commons 图片条目。打开原页后可查看画面。"
	if label := strings.TrimSpace(image.Metadata["LicenseShortName"].Value); label != "" && len(label) <= 60 && !strings.ContainsAny(label, "<>\r\n") {
		description += " 来源页标注 " + label + "。"
	}
	return reference{
		ID: "commons-" + strconv.Itoa(page.ID), Title: title, Template: template,
		Description: description,
		Reason:      "关键词匹配，适合比较画面方向。应用时仍用你的照片，版式由工作台推荐。",
		SourceURL:   source.String(), Kind: "online", Usage: "structure_only",
	}, true
}

func write(w http.ResponseWriter, status int, value result) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
