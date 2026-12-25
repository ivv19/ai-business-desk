package knowledge

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func buildWorkbook(t *testing.T, populate func(*excelize.File)) []byte {
	t.Helper()
	f := excelize.NewFile()
	t.Cleanup(func() { _ = f.Close() })
	populate(f)
	b, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func setWorkbookRow(t *testing.T, f *excelize.File, sheet string, row int, values ...any) {
	t.Helper()
	if err := f.SetSheetRow(sheet, fmt.Sprintf("A%d", row), &values); err != nil {
		t.Fatal(err)
	}
}

func TestXLSXPriceAndPolicyLocations(t *testing.T) {
	raw := buildWorkbook(t, func(f *excelize.File) {
		if err := f.SetSheetName("Sheet1", "外景价目"); err != nil {
			t.Fatal(err)
		}
		setWorkbookRow(t, f, "外景价目", 2, "编号", "名称", "价格（元）", "适用条件", "说明")
		setWorkbookRow(t, f, "外景价目", 5, "solo", "单人外景写真", 599.5, "限市区，工作日", "60 分钟")
		if _, err := f.NewSheet("顾客须知"); err != nil {
			t.Fatal(err)
		}
		setWorkbookRow(t, f, "顾客须知", 3, "须知", "raw-photos", "原片交付", "经基础调色，仅交 JPEG。")
	})
	source, facts, issues, err := parseWorkbook(raw)
	if err != nil || len(issues) != 0 || len(facts) != 2 {
		t.Fatalf("unexpected workbook: %+v %+v %v", facts, issues, err)
	}
	if facts[0].Sheet != "外景价目" || facts[0].Line != 5 || facts[0].PriceMinor != 59950 {
		t.Fatalf("price or citation changed: %+v", facts[0])
	}
	if facts[1].Sheet != "顾客须知" || facts[1].Line != 3 || facts[1].Key != "raw-photos" {
		t.Fatalf("policy citation changed: %+v", facts[1])
	}
	if !strings.Contains(source, `"外景价目" 第 5 行`) || !strings.Contains(source, "599.5") {
		t.Fatalf("preview lacks real row labels: %s", source)
	}
}

func TestXLSXWorkbookReviewRejectsFormulaAndDuplicate(t *testing.T) {
	raw := buildWorkbook(t, func(f *excelize.File) {
		setWorkbookRow(t, f, "Sheet1", 1, "类别", "编号", "名称", "价格（元）", "适用条件", "说明")
		setWorkbookRow(t, f, "Sheet1", 2, "套餐", "solo", "单人外景写真", 599, "工作日下午", "拍摄和精修")
		setWorkbookRow(t, f, "Sheet1", 3, "套餐", "formula", "公式价格", 799, "工作日下午", "拍摄和精修")
		if err := f.SetCellFormula("Sheet1", "D3", "=600+199"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.NewSheet("另一个表"); err != nil {
			t.Fatal(err)
		}
		setWorkbookRow(t, f, "另一个表", 1, "套餐", "solo", "重复套餐", 299, "工作日下午", "拍摄和精修")
	})
	source, facts, issues, err := parseWorkbook(raw)
	if err != nil || len(facts) != 1 || len(issues) != 2 {
		t.Fatalf("expected one safe row and two blocking issues: %+v %+v %v", facts, issues, err)
	}
	if issues[0].Sheet != "Sheet1" || issues[0].Line != 3 || !strings.Contains(issues[0].Message, "D3") ||
		issues[1].Sheet != "另一个表" || issues[1].Line != 1 || !strings.Contains(source, "重复") {
		t.Fatalf("review evidence is incomplete: %+v", issues)
	}
}

func TestXLSXHiddenContentRemainsOutOfPreviewAndFacts(t *testing.T) {
	raw := buildWorkbook(t, func(f *excelize.File) {
		setWorkbookRow(t, f, "Sheet1", 1, "套餐", "solo", "单人外景写真", 599, "工作日下午", "拍摄和精修")
		setWorkbookRow(t, f, "Sheet1", 2, "套餐", "hidden-row", "不公开的行", 999, "内部", "草稿")
		if err := f.SetRowVisible("Sheet1", 2, false); err != nil {
			t.Fatal(err)
		}
		if _, err := f.NewSheet("内部"); err != nil {
			t.Fatal(err)
		}
		setWorkbookRow(t, f, "内部", 1, "套餐", "hidden-sheet", "不公开的工作表资料", 999, "内部", "草稿")
		if err := f.SetSheetVisible("内部", false); err != nil {
			t.Fatal(err)
		}
	})
	source, facts, issues, err := parseWorkbook(raw)
	if err != nil || len(facts) != 1 || len(issues) != 0 ||
		strings.Contains(source, "不公开的") || strings.Count(source, "未参与导入") != 2 {
		t.Fatalf("hidden data should remain excluded with location notices: %s, %+v %+v %v", source, facts, issues, err)
	}
}

func TestUnrecognizedAndDamagedXLSX(t *testing.T) {
	raw := buildWorkbook(t, func(f *excelize.File) {
		setWorkbookRow(t, f, "Sheet1", 1, "未识别的表格")
	})
	if _, facts, issues, err := parseWorkbook(raw); err != nil || len(facts) != 0 || len(issues) == 0 {
		t.Fatalf("unrecognized layout must remain a draft: %+v %+v %v", facts, issues, err)
	}
	if _, _, _, err := parseWorkbook([]byte("not a zip archive")); err == nil {
		t.Fatal("damaged workbook must be rejected")
	}
}
