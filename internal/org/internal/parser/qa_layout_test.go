package parser

// 独立验证（t9）：两种名单来源的列映射与失败边界。期望来自 08 §2.4-6/7、
// 00 §8.1/§8.5 与 07 §3.3，不复用实现者的用例文本。

import (
	"errors"
	"strings"
	"testing"

	"jufe-algo/internal/org/internal/domain"
)

func qaParseTemplate(t *testing.T, fileName string, data []byte) ([]domain.RosterRow, error) {
	t.Helper()
	p, err := For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	return p.Parse(domain.RosterKindAdmin, fileName, data)
}

func TestQATemplateMapsColumnsByHeaderName(t *testing.T) {
	// 列顺序故意打乱：按列位解析会把班级当学号（00 §8.5 #2）。
	csv := "班级,学号,专业,学院,姓名\n软件工程251,0256853,软件工程,信息学院,张三\n"
	rows, err := qaParseTemplate(t, "reordered.csv", []byte(csv))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.StudentID != "2202506853" || row.Name != "张三" || row.ClassName != "软件工程251" ||
		row.College != "信息学院" || row.Major != "软件工程" {
		t.Fatalf("reordered columns mis-mapped: %+v", row)
	}
	if row.RowNo != 2 {
		t.Fatalf("row number = %d, want 2 (first data row after the header)", row.RowNo)
	}
}

func TestQATemplateHeaderErrors(t *testing.T) {
	// 缺必需列（姓名）→ 422，detail 指明缺哪列。
	if _, err := qaParseTemplate(t, "x.csv", []byte("学号,学院,班级\n0256853,信息,软件工程251\n")); err == nil {
		t.Fatal("missing 姓名 column accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("missing column code = %q/%v, want UNPROCESSABLE", code, ok)
	} else if !strings.Contains(err.Error(), "姓名") {
		t.Fatalf("missing-column error must name 姓名: %v", err)
	}

	// 同一字段两列 → 422。
	if _, err := qaParseTemplate(t, "x.csv", []byte("学号,姓名,姓名,班级\n0256853,张三,张三,软件工程251\n")); err == nil {
		t.Fatal("duplicate 姓名 columns accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("duplicate column code = %q/%v, want UNPROCESSABLE", code, ok)
	}

	// 只有表头没有数据行 → 400 INVALID_ARGUMENT（不是 422）。
	if _, err := qaParseTemplate(t, "x.csv", []byte("学号,姓名,班级\n")); err == nil {
		t.Fatal("header-only file accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeInvalidArgument {
		t.Fatalf("header-only code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
}

func TestQAJWCHeaderAliasesAndReorder(t *testing.T) {
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"班级", "学号/工号", "学生姓名", "专业名称", "所属院系"},
		{"虚拟现实技术261", "0256853", "张三", "虚拟现实技术", "虚拟现实学院"},
	}})
	p, err := For(domain.RosterSourceJWC)
	if err != nil {
		t.Fatalf("For(JWC): %v", err)
	}
	rows, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.StudentID != "2202506853" || row.Name != "张三" || row.ClassName != "虚拟现实技术261" ||
		row.College != "虚拟现实学院" || row.Major != "虚拟现实技术" {
		t.Fatalf("JWC alias/reorder mis-mapped: %+v", row)
	}
}

func TestQAJWCTitleRowBlankRowsAndExtraColumns(t *testing.T) {
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"2026VR1班学生名单"},
		jwcHeader(),
		{"0256853", "张三", "信息学院", "软件工程", "虚拟现实技术261", "2026-09-01", "2026", "1030", "江西财经大学"},
		{" ", " ", " ", " ", " ", " ", " ", " ", " "},
		{"0256854", "李四", "信息学院", "软件工程", "虚拟现实技术262", "", "", "", ""},
	}})
	p, _ := For(domain.RosterSourceJWC)
	rows, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (blank row skipped, extra columns ignored)", len(rows))
	}
	if rows[0].RowNo != 3 || rows[1].RowNo != 5 {
		t.Fatalf("row numbers = %d,%d want 3,5 (Excel 1-based, blank row keeps numbering)", rows[0].RowNo, rows[1].RowNo)
	}
}

func TestQAJWCNumericStudentIDIs422WithTextHint(t *testing.T) {
	// Excel 数字单元格把 0256853 存成 256853；不得猜测补 0（00 §8.5 #7、08 §2.4-7）。
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"学号/工号", "姓名", "班级"},
		{256853, "张三", "虚拟现实技术261"},
	}})
	p, _ := For(domain.RosterSourceJWC)
	_, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", data)
	if err == nil {
		t.Fatal("numeric 7-digit student id accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("numeric id code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	msg := err.Error()
	if !strings.Contains(msg, "文本格式") || !strings.Contains(msg, "256853") {
		t.Fatalf("numeric-id error must ask for text format and show the value: %v", msg)
	}
}

func TestQAJWCNameRequiredAndOptionalColumns(t *testing.T) {
	// Q8：数据行姓名为空 → 422 带行号。
	blank := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"学号/工号", "姓名", "班级"},
		{"0256853", "", "虚拟现实技术261"},
	}})
	p, _ := For(domain.RosterSourceJWC)
	if _, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", blank); err == nil {
		t.Fatal("blank student name accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("blank name code = %q/%v, want UNPROCESSABLE", code, ok)
	} else if !strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("blank-name error must carry the row number: %v", err)
	}

	// Q8：表头缺「姓名」列 → 422。
	noName := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"学号/工号", "班级"},
		{"0256853", "虚拟现实技术261"},
	}})
	if _, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", noName); err == nil {
		t.Fatal("header without 姓名 accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("missing-name header code = %q/%v, want UNPROCESSABLE", code, ok)
	}

	// 学院/专业可空（Q8）：解析成功。
	noCollege := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{
		{"学号/工号", "姓名", "班级"},
		{"0256853", "张三", "虚拟现实技术261"},
	}})
	rows, err := p.Parse(domain.RosterKindAdmin, "jwc.xlsx", noCollege)
	if err != nil || len(rows) != 1 || rows[0].College != "" || rows[0].Major != "" {
		t.Fatalf("blank college/major must parse: rows=%+v err=%v", rows, err)
	}
}

func TestQAJWCAcceptsXLSXOnly(t *testing.T) {
	p, _ := For(domain.RosterSourceJWC)
	_, err := p.Parse(domain.RosterKindAdmin, "roster.csv", []byte("学号,姓名,班级\n0256853,张三,A\n"))
	var unsupported *UnsupportedMediaTypeError
	if !errors.As(err, &unsupported) {
		t.Fatalf("csv+JWC err = %T (%v), want UnsupportedMediaTypeError (HTTP 415)", err, err)
	}
}

func TestQASourceSelectionValidation(t *testing.T) {
	if _, err := For(""); err == nil {
		t.Fatal("empty source accepted by parser.For; the app layer must default to TEMPLATE before calling")
	}
	if _, err := For("OTHER"); err == nil {
		t.Fatal("source OTHER accepted")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeInvalidArgument {
		t.Fatalf("source OTHER code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
	for _, source := range []string{domain.RosterSourceTemplate, domain.RosterSourceJWC} {
		if _, err := For(source); err != nil {
			t.Errorf("For(%q): %v", source, err)
		}
	}
}
