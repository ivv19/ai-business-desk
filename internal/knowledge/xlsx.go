package knowledge

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

const (
	maxWorkbookSheets = 12
	maxWorkbookRow    = 500
	maxWorkbookCols   = 6
	maxInflatedBytes  = 8 << 20
)

var priceHeader = []string{"编号", "名称", "价格(元)", "适用条件", "说明"}
var categoryHeader = []string{"类别", "编号", "名称", "价格(元)", "适用条件", "说明"}

type workbookReview struct {
	source strings.Builder
	facts  []Fact
	issues []Issue
	seen   map[string]Fact
}

func parseWorkbook(raw []byte) (string, []Fact, []Issue, error) {
	options := excelize.Options{
		RawCellValue: true, UnzipSizeLimit: maxInflatedBytes, UnzipXMLSizeLimit: maxInflatedBytes,
	}
	book, err := excelize.OpenReader(bytes.NewReader(raw), options)
	if err != nil {
		return "", nil, nil, errors.New("无法读取 .xlsx 工作簿，请检查文件是否损坏或受密码保护")
	}
	defer book.Close()
	sheets := book.GetSheetList()
	if len(sheets) > maxWorkbookSheets {
		return "", nil, nil, errors.New("工作簿超过 12 个工作表，请拆成较小的价目表")
	}
	result := workbookReview{
		facts: make([]Fact, 0), issues: make([]Issue, 0), seen: make(map[string]Fact),
	}
	for _, name := range sheets {
		visible, err := book.GetSheetVisible(name)
		if err != nil {
			return "", nil, nil, errors.New("无法读取工作表状态")
		}
		if !visible {
			fmt.Fprintf(&result.source, "工作表 %q 已隐藏，未参与导入。\n", name)
			continue
		}
		if err := result.readSheet(book, name); err != nil {
			return "", nil, nil, err
		}
	}
	if len(result.facts) == 0 {
		result.issue("", 0, "没有可发布的 Excel 条目，请使用示例表头或在首列标明套餐、须知。")
	}
	return result.source.String(), result.facts, result.issues, nil
}

func (r *workbookReview) issue(sheet string, row int, message string) {
	r.issues = append(r.issues, Issue{Sheet: sheet, Line: row, Message: message})
	fmt.Fprintf(&r.source, "待核对 %q 第 %d 行：%s\n", sheet, row, message)
}

func headerOf(cells []string) string {
	if len(cells) != len(priceHeader) && len(cells) != len(categoryHeader) {
		return ""
	}
	normalized := make([]string, len(cells))
	parentheses := strings.NewReplacer("（", "(", "）", ")")
	for i, cell := range cells {
		normalized[i] = parentheses.Replace(cell)
	}
	switch {
	case slices.Equal(normalized, priceHeader):
		return "price"
	case slices.Equal(normalized, categoryHeader):
		return "category"
	default:
		return ""
	}
}

func (r *workbookReview) readSheet(book *excelize.File, name string) error {
	rows, err := book.Rows(name)
	if err != nil {
		return errors.New("无法读取工作表数据")
	}
	defer rows.Close()
	layout := ""
	for line := 1; rows.Next(); line++ {
		if line > maxWorkbookRow {
			r.issue(name, line, "最多检查到第 500 行，请拆分工作表。")
			break
		}
		if len(r.issues) >= maxFacts {
			return errors.New("待核对项目过多，请先检查工作簿的表头与字段")
		}
		cells, err := rows.Columns(excelize.Options{RawCellValue: true})
		if err != nil {
			return errors.New("工作表包含无法读取的单元格")
		}
		for i, cell := range cells {
			cells[i] = strings.TrimSpace(cell)
		}
		for len(cells) > 0 && cells[len(cells)-1] == "" {
			cells = cells[:len(cells)-1]
		}
		if len(cells) == 0 {
			continue
		}
		if rows.GetRowOpts().Hidden {
			fmt.Fprintf(&r.source, "工作表 %q 第 %d 行已隐藏，未参与导入。\n", name, line)
			continue
		}
		header := headerOf(cells)
		if header == "" && layout == "" && cells[0] != "套餐" && cells[0] != "须知" {
			continue
		}
		if problem := validateWorkbookRow(book, name, line, cells); problem != "" {
			r.issue(name, line, problem)
			continue
		}
		if header != "" {
			layout = header
			fmt.Fprintf(&r.source, "工作表 %q 第 %d 行：%s\n", name, line, strings.Join(cells, " | "))
			continue
		}
		r.addWorkbookRow(name, line, layout, cells)
		if r.source.Len() > maxDocumentBytes {
			return errors.New("Excel 提取后的预览过长，请拆分工作簿")
		}
	}
	if rows.Error() != nil {
		return errors.New("工作表数据不完整，请重新保存后上传")
	}
	return nil
}

func validateWorkbookRow(book *excelize.File, name string, row int, cells []string) string {
	if len(cells) > maxWorkbookCols {
		return "发现超出模板范围的单元格，请核对列对应关系。"
	}
	for i := 1; i <= maxWorkbookCols; i++ {
		cell, err := excelize.CoordinatesToCellName(i, row)
		if err != nil {
			return "无法识别单元格位置。"
		}
		formula, err := book.GetCellFormula(name, cell)
		if err != nil {
			return "无法检查单元格是否包含公式。"
		}
		if formula != "" {
			return "检测到公式单元格 " + cell + "，请核对后粘贴为值再上传。"
		}
	}
	for _, cell := range cells {
		if utf8.RuneCountInString(cell) > 800 {
			return "单元格文字最多 800 字。"
		}
		if _, err := documentText([]byte(cell)); err != nil {
			return err.Error()
		}
	}
	return ""
}

func (r *workbookReview) addWorkbookRow(name string, line int, layout string, cells []string) {
	parts := cells
	if layout == "price" && cells[0] != "套餐" && cells[0] != "须知" {
		parts = append([]string{"套餐"}, cells...)
	}
	if parts[0] != "套餐" && parts[0] != "须知" {
		r.issue(name, line, "类别请填写「套餐」或「须知」。")
		return
	}
	fact, problem := parseLine(parts, line)
	if problem != "" {
		r.issue(name, line, problem)
		return
	}
	if previous, exists := r.seen[fact.Key]; exists {
		r.issue(name, line, fmt.Sprintf("编号与工作表 %q 第 %d 行重复，请先核对。", previous.Sheet, previous.Line))
		return
	}
	if len(r.facts) == maxFacts {
		r.issue(name, line, "条目达到单文件限制，请拆分工作簿。")
		return
	}
	fact.Sheet = name
	r.seen[fact.Key] = fact
	r.facts = append(r.facts, fact)
	fmt.Fprintf(&r.source, "工作表 %q 第 %d 行：%s\n", name, line, strings.Join(cells, " | "))
}
