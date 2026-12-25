package knowledge

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxPDFBytes = 2 << 20
const maxPDFPages = 12
const maxPDFOutput = 2*maxDocumentBytes + (16 << 10)

//go:embed pdf_extract.py
var pdfWorker string

var (
	errPDFUnavailable = errors.New("文字型 PDF 解析服务暂不可用，请稍后再试，或使用 UTF-8 TXT、Markdown 上传。")
	errPDFOutputLimit = errors.New("PDF extraction output exceeds limit")
	pdfParsers        = make(chan struct{}, 2)
)

type PDFPage struct {
	Page int    `json:"page"`
	Text string `json:"text"`
}

type pdfWorkerPage struct {
	PDFPage
	Issue string `json:"issue"`
}

type pdfWorkerResult struct {
	Pages []pdfWorkerPage `json:"pages"`
	Page  int             `json:"page"`
	Issue string          `json:"issue"`
}

func parsePDF(ctx context.Context, raw []byte) ([]PDFPage, []Fact, []Issue, error) {
	if len(raw) > maxPDFBytes || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		return nil, nil, nil, errors.New("请选择有效的 PDF 文件，文件大小最多 2 MiB。")
	}
	result, err := extractPDF(ctx, raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if result.Issue == "unavailable" {
		return nil, nil, nil, errPDFUnavailable
	}
	pages, facts, issues := parsePDFPages(result)
	return pages, facts, issues, nil
}

func extractPDF(ctx context.Context, raw []byte) (pdfWorkerResult, error) {
	select {
	case pdfParsers <- struct{}{}:
		defer func() { <-pdfParsers }()
	case <-ctx.Done():
		return pdfWorkerResult{}, ctx.Err()
	default:
		return pdfWorkerResult{}, fmt.Errorf("正在解析其他 PDF，请稍后重试。%w", errPDFUnavailable)
	}
	python, err := pdfPython()
	if err != nil {
		return pdfWorkerResult{}, errPDFUnavailable
	}
	workerCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	command := exec.CommandContext(workerCtx, python, "-I", "-X", "utf8", "-c", pdfWorker)
	command.WaitDelay = time.Second
	command.Env = pdfEnvironment()
	command.Stdin = bytes.NewReader(raw)
	output := &pdfOutput{}
	command.Stdout = output
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		switch {
		case ctx.Err() != nil:
			return pdfWorkerResult{}, ctx.Err()
		case workerCtx.Err() == context.DeadlineExceeded:
			return pdfWorkerResult{Issue: "timeout"}, nil
		case output.exceeded:
			return pdfWorkerResult{Issue: "text_limit"}, nil
		default:
			return pdfWorkerResult{}, errPDFUnavailable
		}
	}
	var result pdfWorkerResult
	if err := json.Unmarshal(output.buffer.Bytes(), &result); err != nil || len(result.Pages) > maxPDFPages || len(result.Pages) == 0 && result.Issue == "" {
		return pdfWorkerResult{}, errPDFUnavailable
	}
	for i, page := range result.Pages {
		if page.Page != i+1 {
			return pdfWorkerResult{}, errPDFUnavailable
		}
	}
	return result, nil
}

func pdfPython() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("DESK_PDF_PYTHON")); configured != "" {
		if !filepath.IsAbs(configured) {
			return "", errPDFUnavailable
		}
		return exec.LookPath(configured)
	}
	python, err := exec.LookPath("python3")
	if err == nil {
		return python, nil
	}
	return exec.LookPath("python")
}

func pdfEnvironment() []string {
	var env []string
	for _, name := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR"} {
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

type pdfOutput struct {
	buffer   bytes.Buffer
	exceeded bool
}

func (o *pdfOutput) Write(p []byte) (int, error) {
	if len(p) > maxPDFOutput-o.buffer.Len() {
		o.exceeded = true
		return 0, errPDFOutputLimit
	}
	return o.buffer.Write(p)
}

func parsePDFPages(result pdfWorkerResult) ([]PDFPage, []Fact, []Issue) {
	pages := make([]PDFPage, len(result.Pages))
	facts := make([]Fact, 0)
	issues := make([]Issue, 0)
	if result.Issue != "" {
		issues = append(issues, Issue{Page: result.Page, Message: pdfIssue(result.Issue)})
	}
	firstPage := make(map[string]int)
	for i, page := range result.Pages {
		pages[i] = page.PDFPage
		if page.Issue != "" {
			issues = append(issues, Issue{Page: page.Page, Message: pdfIssue(page.Issue)})
			continue
		}
		if len(issues) > maxFacts {
			continue
		}
		pageFacts, pageIssues := parsePDFPolicyPage(page.PDFPage, firstPage, maxFacts-len(facts), maxFacts-len(issues))
		facts = append(facts, pageFacts...)
		issues = append(issues, pageIssues...)
	}
	return pages, facts, issues
}

func parsePDFPolicyPage(page PDFPage, firstPage map[string]int, factLimit, issueLimit int) ([]Fact, []Issue) {
	lines := strings.Split(strings.TrimSpace(page.Text), "\n")
	var facts []Fact
	var issues []Issue
	for index, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || index == 0 && (line == "外景摄影预约须知" || line == "摄影预约须知") {
			continue
		}
		pageLabel := strconv.Itoa(page.Page)
		if index == len(lines)-1 && (line == "第"+pageLabel+"页" || line == "第 "+pageLabel+" 页") {
			continue
		}
		if len(issues) >= issueLimit || len(facts) >= factLimit {
			issues = append(issues, Issue{Page: page.Page, Line: index + 1, Message: "达到单文件检查上限。请拆分 PDF 或修正已列出的待核对项。"})
			break
		}
		fact, problem := parsePDFPolicyLine(line, index+1)
		if problem == "" && firstPage[fact.Key] != 0 {
			problem = fmt.Sprintf("须知编号与第 %d 页的条目重复或冲突，请核对后重新上传。", firstPage[fact.Key])
		}
		if problem != "" {
			issues = append(issues, Issue{Page: page.Page, Line: index + 1, Message: problem})
			continue
		}
		fact.Page = page.Page
		facts = append(facts, fact)
		firstPage[fact.Key] = page.Page
	}
	if len(facts) == 0 && len(issues) == 0 {
		issues = append(issues, Issue{Page: page.Page, Message: "本页没有可发布的须知，请删除空白页或按 PDF 示例填写。"})
	}
	return facts, issues
}

func parsePDFPolicyLine(line string, index int) (Fact, string) {
	parts := columns(line)
	if parts[0] != "须知" {
		return Fact{}, "无法可靠辨认本行。PDF 只接受独立一行的「须知 | 编号 | 标题 | 条款」，请按示例调整。"
	}
	return parseLine(parts, index)
}

func pdfIssue(code string) string {
	switch code {
	case "encrypted":
		return "PDF 已加密。请上传解除密码及权限限制的副本。"
	case "file_limit":
		return "PDF 文件不能超过 2 MiB。"
	case "page_limit":
		return "PDF 最多支持 12 页，请拆分之后重试。"
	case "text_limit":
		return "PDF 可提取文字超过单文件限制，请拆分之后重试。"
	case "unsupported_document":
		return "PDF 包含表单或可切换图层，无法确认全部条款。请上传单栏文字版。"
	case "unsupported_page":
		return "本页包含图片、扫描内容、表单或复杂版式，无法验证全部文字。请用文字重新导出。"
	case "no_text":
		return "本页没有可读文字，可能是空白页或扫描件。请删除空白页或上传文字版。"
	case "unstable_layout":
		return "本页不同读取方式得到的文字行不一致。请按示例使用单栏排版，每条须知独占一行。"
	case "unreadable_page":
		return "本页文字无法可靠提取。请重新导出，或用 UTF-8 TXT、Markdown 上传。"
	case "timeout":
		return "PDF 未能在限定时间内完成解析。请拆成小文件或改用 UTF-8 TXT、Markdown。"
	default:
		return "PDF 结构无法可靠读取。请重新导出后上传。"
	}
}
