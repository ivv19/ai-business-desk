package graphicflow

import (
	"net/http"
	"slices"
	"strings"
)

const (
	visualHierarchy = "https://www.nngroup.com/articles/principles-visual-design/"
	coffeeArt       = "https://www.neiluhl.com/peets-coffee"
	coffeeSpace     = "https://www.archdaily.com/zh/1009644/3halfcoffee-some-thoughtskong-jian-she-ji-gong-zuo-shi"
	coffeeGuide     = "https://www.theinfatuation.com/new-york/guides/best-coffee-nyc"
	coverTitleGuide = "https://support.google.com/youtube/answer/12340300"
)

type assetCue struct {
	Kind  string `json:"kind"`
	Focus string `json:"focus,omitempty"`
}

type coverAsset struct {
	assetCue
	Width  int `json:"width"`
	Height int `json:"height"`
}

type coverRequest struct {
	Format          string       `json:"format"`
	Goal            string       `json:"goal"`
	Brief           string       `json:"brief"`
	Assets          []coverAsset `json:"assets"`
	Focus           string       `json:"focus,omitempty"`
	PreferredRecipe string       `json:"preferred_recipe,omitempty"`
	Seen            []string     `json:"seen"`
	Demo            bool         `json:"demo,omitempty"`
}

type coverPlan struct {
	recipe
	Direction   string `json:"art_direction,omitempty"`
	LeadIndex   int    `json:"lead_index"`
	FocalX      int    `json:"focal_x"`
	FocalY      int    `json:"focal_y"`
	ProtectMain bool   `json:"protect_main"`
	Headline    string `json:"headline,omitempty"`
	Subheadline string `json:"subheadline,omitempty"`
	Caption     string `json:"caption,omitempty"`
	Variant     int    `json:"variant,omitempty"`
}

type coverResults struct {
	Items     []coverPlan `json:"items"`
	Exhausted bool        `json:"exhausted"`
}

func validKind(value string) bool {
	return slices.Contains([]string{"", "food", "product", "person", "interior", "landscape", "other"}, value)
}

func validFocus(value string) bool {
	return slices.Contains([]string{"", "left", "center", "right", "upper", "lower"}, value)
}

func coverPlansHandler(w http.ResponseWriter, request *http.Request) {
	var input coverRequest
	if !read(w, request, 12<<10, &input) || !validDesign(input.Format, len(input.Assets)) || !validGoal(input.Goal) ||
		!boundedText(input.Brief, 500) || !validFocus(input.Focus) || !validSeen(input.Seen) ||
		(input.PreferredRecipe != "" && catalog[input.PreferredRecipe].key == "") {
		write(w, http.StatusBadRequest, map[string]string{"error": "请检查照片素材、图文形式和创作要求。"})
		return
	}
	for _, asset := range input.Assets {
		if asset.Width < 1 || asset.Width > 16384 || asset.Height < 1 || asset.Height > 16384 || !validKind(asset.Kind) || !validFocus(asset.Focus) {
			write(w, http.StatusBadRequest, map[string]string{"error": "素材尺寸或主体类型无效。"})
			return
		}
	}
	items := planCovers(input)
	items = slices.DeleteFunc(items, func(item coverPlan) bool { return slices.Contains(input.Seen, item.ID) })
	limit := min(3, len(items))
	write(w, http.StatusOK, coverResults{Items: items[:limit], Exhausted: len(items) <= limit})
}

type coverSubject struct {
	name, main, secondary     string
	photo, story, reverse     string
	question                  string
	photoSource, storySource  string
	questionSource            string
	questionSupport, guidance string
}

var coffeeSubject = coverSubject{
	name: "coffee", main: "food", secondary: "interior", photo: "一杯咖啡的近景", story: "一杯咖啡和它的空间", reverse: "先看咖啡，再看店内", question: "咖啡店里是什么样？",
	photoSource: coffeeArt, storySource: coffeeSpace, questionSource: coffeeGuide,
	questionSupport: "先从实拍看空间", guidance: "喝咖啡时，你更喜欢一个人安静坐坐，还是和朋友一起？从实拍里看看这个空间。",
}

var diningSubject = coverSubject{
	name: "dining", main: "food", secondary: "interior", photo: "先看一道菜的细节", story: "从用餐空间看到盘里", reverse: "看完菜，再看餐厅", question: "想来吃饭，环境怎么样？",
	photoSource: visualHierarchy, storySource: coffeeSpace, questionSource: coverTitleGuide,
	questionSupport: "给你看实拍里的空间", guidance: "你喜欢怎样的用餐环境？先从实拍里看看这个空间。",
}

var photoSubject = coverSubject{
	name: "photo", main: "person", secondary: "landscape", photo: "先看一张约拍成片", story: "从取景环境看到人物成片", reverse: "人物和背景怎么搭？", question: "约拍成片是什么样？",
	photoSource: visualHierarchy, storySource: gridSource, questionSource: coverTitleGuide,
	questionSupport: "先看人物和画面的关系", guidance: "先看这张作品的取景、光线和人物位置。想拍这样的画面，可以说说你喜欢的光线和场景。",
}

var craftSubject = coverSubject{
	name: "craft", main: "product", photo: "手作作品近看", story: "从整体看手作细节", question: "手作的纹理，近看怎样？",
	photoSource: visualHierarchy, storySource: gridSource, questionSource: coverTitleGuide,
	questionSupport: "从实拍看轮廓和表面", guidance: "先看作品轮廓，再看放大后的表面。想看某个部位，可以说说你最在意什么。",
}

var serviceSubject = coverSubject{
	name: "service", main: "product", photo: "设备局部实拍", story: "从整体看到设备细节", question: "这处细节放大怎么看？",
	photoSource: visualHierarchy, storySource: gridSource, questionSource: coverTitleGuide,
	questionSupport: "从原照放大看局部", guidance: "先从这张图看清设备细节。遇到类似的情况，可以说说哪里出现了问题。",
}

func detectSubject(brief string) coverSubject {
	brief = strings.ToLower(brief)
	includes := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(brief, word) })
	}
	switch {
	case includes("约拍", "客片", "摄影", "写真", "旅拍", "成片"):
		return photoSubject
	case includes("咖啡店", "咖啡馆", "咖啡", "手冲", "coffee"):
		return coffeeSubject
	case includes("餐厅", "探店", "粤菜", "菜品", "餐饮", "餐馆"):
		return diningSubject
	case includes("手作", "手工", "陶艺", "器物", "木作", "手工艺"):
		return craftSubject
	case includes("维修", "清洁设备", "翻新", "维护设备"):
		return serviceSubject
	default:
		return coverSubject{photo: "先看这张照片", story: "放大看一处细节", photoSource: visualHierarchy, storySource: gridSource}
	}
}

func subjectIndex(assets []coverAsset, kind string) int {
	if kind == "" {
		return -1
	}
	return slices.IndexFunc(assets, func(asset coverAsset) bool { return asset.Kind == kind })
}

func enoughDetail(asset coverAsset) bool {
	return min(asset.Width, asset.Height) >= 1000 && (asset.Kind == "food" || asset.Kind == "product")
}

func focalPoint(focus string) (int, int) {
	switch focus {
	case "left":
		return 34, 50
	case "right":
		return 66, 50
	case "upper":
		return 50, 36
	case "lower":
		return 50, 64
	default:
		return 50, 50
	}
}

func planCovers(input coverRequest) []coverPlan {
	if input.Format == "strip" {
		items := make([]coverPlan, 0, 6)
		for _, layout := range ranked(input.Format, len(input.Assets), input.Goal, input.Brief, input.PreferredRecipe) {
			items = append(items, coverPlan{recipe: layout, FocalX: 50, FocalY: 50})
		}
		return items
	}

	subject := detectSubject(input.Brief)
	mainMatch := subjectIndex(input.Assets, subject.main)
	secondaryMatch := subjectIndex(input.Assets, subject.secondary)
	primary := max(0, mainMatch)
	items := make([]coverPlan, 0, 6)
	add := func(key, direction, label, note, headline, subtitle, caption, source, evidence string, lead, variant int) {
		asset := input.Assets[lead]
		focus := asset.Focus
		if focus == "" && lead == 0 {
			focus = input.Focus
		}
		x, y := focalPoint(focus)
		protect := asset.Kind == "person" || asset.Kind == "" || asset.Kind == "other"
		font := "sans"
		if direction == "photo" || direction == "story" {
			font = "serif"
		}
		items = append(items, coverPlan{
			recipe: recipe{ID: input.Format + "-" + key, Title: label, Description: note, Format: input.Format,
				Recipe: directionRecipe(input.Format, direction, variant), Font: font, SourceURL: source, SourceKind: "curated", Evidence: evidence},
			Direction: direction, LeadIndex: lead, FocalX: x, FocalY: y, ProtectMain: protect,
			Headline: headline, Subheadline: subtitle, Caption: caption, Variant: variant,
		})
	}

	headline := kindHeadline(input.Assets[primary].Kind)
	if mainMatch >= 0 {
		headline = subject.photo
		if input.Demo && subject.name == "coffee" {
			headline = "周末，喝杯咖啡"
		}
	}
	add("photo-main", "photo", "一张原照做主图", "让照片先被看见，再用一句话交代主题。", headline, "", "", subject.photoSource,
		"主次依据 · 大面积主图和一行标题可以在缩图里快速辨认。", primary, 0)

	storyLead := compatibleStoryLead(mainMatch, secondaryMatch)
	soloDetail := input.Format == "collage" && len(input.Assets) == 1 && enoughDetail(input.Assets[0])
	if storyLead >= 0 {
		storyHeadline := subject.story
		if input.Demo && subject.name == "coffee" {
			storyHeadline = "从一杯咖啡到一张椅子"
		}
		add("story-pair", "story", "主图带出场景", "大照片交代场景，小照片补一个看得见的细节。", storyHeadline, "", "", subject.storySource,
			"素材依据 · 一张展示场景，另一张展示主体，作品需核对二者是否属于同一选题。", storyLead, 0)
		// Booking inquiries lead with a portfolio sample. The location remains an alternative.
		if subject.name != "photo" || input.Goal != "inquiry" {
			items[0], items[1] = items[1], items[0]
		}
	} else if soloDetail {
		detailHeadline := "同一张照片，放大看细节"
		if mainMatch == 0 && subject.secondary == "" {
			detailHeadline = subject.story
		}
		add("story-detail", "story", "同一原照看整体与局部", "保留原片，再用同一张图放大一处细节。", detailHeadline, "", "", subject.storySource,
			"素材依据 · 当前只有一张足够清晰的原照，局部直接从原照取图。", 0, 0)
	}

	questionLead := questionAsset(input, subject, mainMatch, secondaryMatch)
	if questionLead >= 0 {
		questionHeadline, questionSupport := subject.question, subject.questionSupport
		if input.Demo && subject.name == "coffee" {
			questionHeadline, questionSupport = "喝咖啡，想坐哪？", "看看实拍里的椅子和小桌"
		}
		add("question-visible", "question", "用一个具体问题开头", "标题先说明读者为什么点开，原照负责给出第一条答案。", questionHeadline, questionSupport, subject.guidance, subject.questionSource,
			"文案依据 · 只承诺原照中看得到的事项。地址、价格、优惠和预约状态由经营者核对。", questionLead, 0)
	}
	primaryPlans := len(items)
	for index, item := range items[:primaryPlans] {
		if input.PreferredRecipe != "" && (item.Recipe == input.PreferredRecipe || item.Direction == referenceDirection(input.PreferredRecipe)) {
			copy(items[1:index+1], items[:index])
			items[0] = item
			break
		}
	}

	if other := otherSubject(input.Assets, primary); other >= 0 {
		add("photo-alternate", "photo", "从另一张照片切入", "先换观察对象，保留一个清楚的画面中心。", kindHeadline(input.Assets[other].Kind), "", "", visualHierarchy,
			"主次依据 · 换一张原照做视觉重点，每张封面只讲一件事。", other, 1)
	} else if len(input.Assets) > 1 || enoughDetail(input.Assets[primary]) {
		alternateHeadline := kindHeadline(input.Assets[primary].Kind)
		if mainMatch >= 0 && subject.name == "craft" {
			alternateHeadline = "从轮廓看这件手作"
		}
		add("photo-observe", "photo", "把视线收回主体", "换一种照片和标题的比例，让读者看清原照主体。", alternateHeadline, "", "", visualHierarchy,
			"主次依据 · 放大真实可见元素。", primary, 1)
	}

	if storyLead >= 0 {
		reverseHeadline := subject.reverse
		if input.Demo && subject.name == "coffee" {
			reverseHeadline = "先看咖啡，再看座位"
		}
		add("story-reverse", "story", "先看主体，再看环境", "调换照片主次，从内容对象开始，再补环境。", reverseHeadline, "", "", subject.storySource,
			"素材依据 · 两张图支持从主体到环境的阅读顺序。", primary, 1)
	}
	return items
}

func referenceDirection(recipe string) string {
	switch recipe {
	case "hero", "editorial":
		return "photo"
	case "story", "detail", "asym", "diagonal", "stack", "contact":
		return "story"
	case "postcard", "split", "guide":
		return "question"
	default:
		return ""
	}
}

func directionRecipe(format, direction string, variant int) string {
	switch format {
	case "collage":
		if direction == "story" {
			if variant > 0 {
				return "diagonal"
			}
			return "asym"
		}
		if direction == "question" {
			return "split"
		}
		return "detail"
	case "pages":
		if direction == "story" {
			if variant > 0 {
				return "sequence"
			}
			return "story"
		}
		if direction == "question" || variant > 0 {
			return "editorial"
		}
		return "hero"
	default:
		if direction == "story" {
			return "asym"
		}
		if direction == "question" {
			return "postcard"
		}
		if variant > 0 {
			return "editorial"
		}
		return "hero"
	}
}

func kindHeadline(kind string) string {
	switch kind {
	case "food":
		return "餐桌上的一帧"
	case "product":
		return "近看这件作品"
	case "person":
		return "镜头里的人物"
	case "interior":
		return "看看这个空间"
	case "landscape":
		return "从风景开始"
	default:
		return "先看这张照片"
	}
}

func otherSubject(assets []coverAsset, lead int) int {
	for index, asset := range assets {
		if index != lead && asset.Kind != "" && asset.Kind != "other" && asset.Kind != assets[lead].Kind {
			return index
		}
	}
	return -1
}

func compatibleStoryLead(primary, secondary int) int {
	// The renderer uses the earliest photo other than the lead for the inset.
	// Require that swapping the first pair preserves the two intended roles.
	if !((primary == 0 && secondary == 1) || (primary == 1 && secondary == 0)) {
		return -1
	}
	return secondary
}

func questionAsset(input coverRequest, subject coverSubject, main, secondary int) int {
	if main < 0 || subject.question == "" || input.Goal == "" {
		return -1
	}
	switch subject.name {
	case "coffee", "dining":
		if input.Goal == "visit" {
			return secondary
		}
	case "photo":
		if input.Goal == "inquiry" {
			return main
		}
	case "craft", "service":
		if enoughDetail(input.Assets[main]) && (input.Goal == "buy" || input.Goal == "inquiry" || input.Goal == "save") {
			return main
		}
	}
	return -1
}
