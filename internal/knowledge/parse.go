package knowledge

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxDocumentBytes = 128 << 10
const maxFacts = 100

type Issue struct {
	Line    int    `json:"line"`
	Sheet   string `json:"sheet,omitempty"`
	Page    int    `json:"page,omitempty"`
	Message string `json:"message"`
}

func documentText(raw []byte) (string, error) {
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("请将文件保存为 UTF-8 后再上传")
	}
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) {
		return "", fmt.Errorf("文件包含不支持的控制字符")
	}
	return text, nil
}

func columns(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	result := strings.Split(line, "|")
	for i := range result {
		result[i] = strings.TrimSpace(result[i])
	}
	return result
}

func factKey(value string) bool {
	if len(value) == 0 || len(value) > 64 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
}

func minorAmount(value string) (int64, bool) {
	whole, fraction, decimal := strings.Cut(value, ".")
	digits := func(s string) bool {
		return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	}
	if len(whole) > 7 || !digits(whole) || decimal && (len(fraction) > 2 || !digits(fraction)) {
		return 0, false
	}
	yuan, _ := strconv.ParseInt(whole, 10, 64)
	fen, _ := strconv.ParseInt(fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
	amount := yuan*100 + fen
	return amount, amount <= 100_000_000
}

func parseLine(parts []string, line int) (Fact, string) {
	f := Fact{Line: line}
	if parts[0] == "套餐" {
		if len(parts) != 6 {
			return f, "请按「套餐 | 编号 | 名称 | 价格（元） | 适用条件 | 说明」填写。"
		}
		f.Kind = "package"
		f.Applicability, f.Text = parts[4], parts[5]
		if f.Applicability == "" || utf8.RuneCountInString(f.Applicability) > 320 {
			return f, "套餐适用条件必填，最多 320 字。"
		}
		amount, ok := minorAmount(parts[3])
		if !ok {
			return f, "价格请填非负元金额，如 599 或 599.50。"
		}
		f.PriceMinor = amount
	} else {
		if len(parts) != 4 {
			return f, "请按「须知 | 编号 | 标题 | 条款」填写。"
		}
		f.Kind = "policy"
		f.Text = parts[3]
	}
	f.Key, f.Title = parts[1], parts[2]
	if !factKey(f.Key) {
		return f, "编号以小写英文字母开头，可用小写字母、数字、连字符或下划线，最多 64 字符。"
	}
	if f.Title == "" || utf8.RuneCountInString(f.Title) > 120 {
		return f, "名称或标题必填，最多 120 字。"
	}
	if f.Text == "" || utf8.RuneCountInString(f.Text) > 800 {
		return f, "说明或条款必填，最多 800 字。"
	}
	return f, ""
}

func parse(text string) ([]Fact, []Issue) {
	facts := make([]Fact, 0)
	issues := make([]Issue, 0)
	firstLine := make(map[string]int)
	for i, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "|") && strings.TrimSpace(line) != "套餐" && strings.TrimSpace(line) != "须知" {
			continue
		}
		parts := columns(line)
		if parts[0] != "套餐" && parts[0] != "须知" {
			continue
		}
		if len(issues) >= maxFacts {
			issues = append(issues, Issue{Line: i + 1, Message: "仍有未检查的条目，请先修正已列问题。"})
			break
		}
		f, problem := parseLine(parts, i+1)
		if problem != "" {
			issues = append(issues, Issue{Line: f.Line, Message: problem})
			continue
		}
		if duplicate := firstLine[f.Key]; duplicate != 0 {
			issues = append(issues, Issue{Line: f.Line, Message: fmt.Sprintf("编号与第 %d 行重复，请先核对。", duplicate)})
			continue
		}
		if len(facts) == maxFacts {
			issues = append(issues, Issue{Line: f.Line, Message: "资料条目达到单文件限制，请拆成更小的文件。"})
			break
		}
		firstLine[f.Key] = f.Line
		facts = append(facts, f)
	}
	if len(facts) == 0 {
		issues = append(issues, Issue{Message: "没有可发布的套餐或须知条目，请按样例格式填写。"})
	}
	return facts, issues
}
