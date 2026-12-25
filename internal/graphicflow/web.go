package graphicflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type webInput struct {
	Brief  string   `json:"brief"`
	Format string   `json:"format"`
	Count  int      `json:"count"`
	Seen   []string `json:"seen"`
	URL    string   `json:"url,omitempty"`
}

var visualTerms = map[string][2]string{
	"cover":   {"封面构图 留白 主图 标题", "editorial photo cover typography negative space"},
	"collage": {"单页照片拼贴 网格 斜切 主图加细节", "photo collage clipping mask grid editorial layout"},
	"pages":   {"多页图文 排版 故事 封面 相册", "photo carousel editorial storytelling photo layout"},
	"strip":   {"全景照片 连续切页 导线 切片", "photo panorama seamless carousel split slices"},
}

func (d *deepseek) webHandler(w http.ResponseWriter, request *http.Request) {
	var in webInput
	if !read(w, request, 14<<10, &in) || !validDesign(in.Format, in.Count) || !boundedText(in.Brief, 500) || !validSeen(in.Seen) {
		write(w, http.StatusBadRequest, map[string]string{"error": "请检查搜索内容和图文形式。"})
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	if in.URL != "" {
		direct, ok := canonicalURL(in.URL)
		if !ok {
			write(w, http.StatusBadRequest, map[string]string{"error": "请输入公开网页链接，也可以上传参考截图。"})
			return
		}
		in.URL = direct
	}
	if d.key == "" {
		write(w, http.StatusOK, recipeResults{Items: []recipe{}, Status: "unavailable", Message: "网上参考暂不可用，可以继续用已有试排。"})
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 20*time.Second)
	defer cancel()
	write(w, http.StatusOK, d.findWebReferences(ctx, in))
}

func cleanQuery(value string) string {
	parts := make([]string, 0, 9)
	for _, word := range strings.Fields(value) {
		if strings.Contains(word, "://") || strings.Contains(word, "@") {
			continue
		}
		parts = append(parts, strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				return r
			}
			return ' '
		}, word))
	}
	return limitText(strings.Join(strings.Fields(strings.Join(parts, " ")), " "), 80)
}

func limitText(value string, limit int) string {
	letters := []rune(value)
	return string(letters[:min(len(letters), limit)])
}

func canonicalURL(raw string) (string, bool) {
	if len(raw) > 2048 || !utf8.ValidString(raw) {
		return "", false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") ||
		parsed.Opaque != "" || (parsed.Port() != "" && !((parsed.Port() == "443" && parsed.Scheme == "https") || (parsed.Port() == "80" && parsed.Scheme == "http"))) {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return "", false
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".test", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return "", false
		}
	}
	parsed.Host = host
	parsed.Fragment, parsed.RawFragment = "", ""
	query := parsed.Query()
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "utm_") || slices.Contains([]string{"fbclid", "igshid", "gclid", "mc_cid"}, strings.ToLower(key)) {
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), true
}

func (d *deepseek) findWebReferences(ctx context.Context, in webInput) recipeResults {
	result := recipeResults{Items: []recipe{}, Status: "empty", Exhausted: true}
	if in.URL != "" {
		if card, ok := d.verifyWebPage(ctx, in.Format, in.URL); ok {
			result.Items, result.Status = []recipe{card}, "ready"
		} else {
			result.Message = "这条链接没有读到可用的版式依据，可以上传参考截图。"
		}
		return result
	}
	terms := visualTerms[in.Format]
	queries := [2]string{strings.TrimSpace(terms[0] + " " + cleanQuery(in.Brief)), terms[1]}
	var searches [2][]string
	var errs [2]error
	var workers sync.WaitGroup
	for index, query := range queries {
		workers.Add(1)
		go func() {
			defer workers.Done()
			searches[index], errs[index] = d.searchPages(ctx, query)
		}()
	}
	workers.Wait()
	if errs[0] != nil && errs[1] != nil {
		result.Status = "unavailable"
		result.Message = "这次没连上搜索，已有试排可以继续用。"
		return result
	}
	sources := make([]string, 0, 8)
	for index := 0; index < max(len(searches[0]), len(searches[1])) && len(sources) < 8; index++ {
		for _, group := range searches {
			if index < len(group) && !slices.Contains(sources, group[index]) && !slices.ContainsFunc(in.Seen, func(id string) bool {
				return strings.HasSuffix(id, "-"+sourceID(group[index]))
			}) {
				sources = append(sources, group[index])
			}
		}
	}
	if len(sources) > 8 {
		sources = sources[:8]
	}
	verified := make([]recipe, len(sources))
	for index, source := range sources {
		workers.Add(1)
		go func() {
			defer workers.Done()
			verified[index], _ = d.verifyWebPage(ctx, in.Format, source)
		}()
	}
	workers.Wait()
	for _, card := range verified {
		if card.ID == "" || slices.ContainsFunc(in.Seen, func(id string) bool { return strings.HasPrefix(id, "web-"+card.Recipe+"-") }) ||
			slices.ContainsFunc(result.Items, func(current recipe) bool { return current.Recipe == card.Recipe }) {
			continue
		}
		if len(result.Items) == 3 {
			result.Exhausted = false
			break
		}
		result.Items = append(result.Items, card)
	}
	if len(result.Items) != 0 {
		result.Status = "ready"
	} else {
		result.Message = "目前没有新的、可核查的网上参考。已有试排可以继续用。"
	}
	return result
}

func (d *deepseek) searchPages(ctx context.Context, query string) ([]string, error) {
	var result struct {
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if err := d.post(ctx, "/v1/tools/search", map[string]any{"query": limitText(query, 128), "count": 10}, &result, 128<<10); err != nil {
		return nil, err
	}
	var sources []string
	for _, item := range result.Results {
		if source, ok := canonicalURL(item.URL); ok && !slices.Contains(sources, source) {
			sources = append(sources, source)
		}
	}
	return sources, nil
}

func sourceID(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:8])
}

func (d *deepseek) verifyWebPage(ctx context.Context, format, source string) (recipe, bool) {
	var page struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := d.post(ctx, "/v1/tools/fetch", map[string]string{"url": source}, &page, 256<<10); err != nil {
		return recipe{}, false
	}
	if len(strings.TrimSpace(page.Content)) < 100 || isGatePage(page.Title) {
		return recipe{}, false
	}
	key, evidence := evidenceFor(page.Content, formatRecipes[format])
	if key == "" {
		return recipe{}, false
	}
	entry := catalog[key]
	return recipe{
		ID: "web-" + entry.key + "-" + sourceID(source), Title: safeHeading(page.Title, entry.title),
		Description: "可借鉴「" + entry.title + "」。用你的素材试排。", Format: format, Recipe: key,
		Font: entry.font, SourceURL: source, SourceKind: "web", Evidence: evidence, ObservedAt: time.Now().UTC().Format(time.RFC3339),
	}, true
}

func isGatePage(title string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	for _, phrase := range []string{"access denied", "request blocked", "just a moment", "captcha", "page not found", "sign in", "please log", "请登录", "访问受限", "无法访问", "安全验证", "内容不存在"} {
		if strings.Contains(title, phrase) {
			return true
		}
	}
	return false
}

func evidenceFor(content string, recipes []string) (string, string) {
	bestLength := 0
	var bestRecipe, bestEvidence string
	for _, line := range strings.Split(content, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if utf8.RuneCountInString(line) < 15 || isGatePage(line) || strings.HasPrefix(line, "http") || strings.HasPrefix(line, "![") {
			continue
		}
		for _, key := range recipes {
			for _, cue := range catalog[key].cues {
				size := utf8.RuneCountInString(cue)
				if size <= bestLength {
					continue
				}
				lower := strings.ToLower(line)
				if offset := strings.Index(lower, cue); offset >= 0 {
					// Match position within the lower-cased string by characters, not bytes.
					before := utf8.RuneCountInString(lower[:offset])
					chars := []rune(line)
					start := min(max(before-16, 0), len(chars))
					bestLength, bestRecipe = size, key
					bestEvidence = foldVisible(string(chars[start:min(start+40, len(chars))]))
				}
			}
		}
	}
	return bestRecipe, bestEvidence
}

func safeHeading(title, fallback string) string {
	title = foldVisible(title)
	if title == "" {
		return fallback
	}
	return limitText(title, 76)
}

func foldVisible(input string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || strings.ContainsRune("<>[]()`,*#", r) {
			return ' '
		}
		return r
	}, input)), " ")
}
