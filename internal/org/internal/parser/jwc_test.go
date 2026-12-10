package parser

// Parser-level tests for the JWC layout (00 §8.5). Fixtures are synthetic and
// built with excelize in memory: no real student data is ever stored here.

import (
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"jufe-algo/internal/org/internal/domain"
)

// sheetFixture is one worksheet built for a test.
type sheetFixture struct {
	name string
	rows [][]any
}

// buildWorkbook renders the given sheets into xlsx bytes.
func buildWorkbook(t *testing.T, sheets ...sheetFixture) []byte {
	t.Helper()
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()
	for index, sheet := range sheets {
		name := sheet.name
		if index == 0 {
			if err := workbook.SetSheetName(workbook.GetSheetName(0), name); err != nil {
				t.Fatalf("rename sheet: %v", err)
			}
		} else if _, err := workbook.NewSheet(name); err != nil {
			t.Fatalf("new sheet %q: %v", name, err)
		}
		for rowIndex, row := range sheet.rows {
			for colIndex, value := range row {
				axis, err := excelize.CoordinatesToCellName(colIndex+1, rowIndex+1)
				if err != nil {
					t.Fatalf("cell name: %v", err)
				}
				if err := workbook.SetCellValue(name, axis, value); err != nil {
					t.Fatalf("set cell %s: %v", axis, err)
				}
			}
		}
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buffer.Bytes()
}

// jwcHeader is the real export's header row (00 §8.1), including the columns
// the import ignores.
func jwcHeader() []any {
	return []any{"学号/工号", "姓名", "院系", "专业", "班级", "加入时间", "入学年份", "学校代码", "学校"}
}

// studentID renders a synthetic canonical 10-digit id for row n (1-based).
func studentID(n int) string {
	digits := []byte("2202500000")
	value := n
	for pos := len(digits) - 1; pos >= 0 && value > 0; pos-- {
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(digits)
}

// jwcClass returns the class name used by the real sample for data row n.
func jwcClass(n int) string {
	switch {
	case n <= 19:
		return "虚拟现实技术261"
	case n <= 35:
		return "虚拟现实技术262"
	case n <= 46:
		return "虚拟现实技术263"
	default:
		return "软件工程(VR与AI技术)261"
	}
}

// jwcMajor returns the major for data row n (46 VR, 2 software engineering).
func jwcMajor(n int) string {
	if n > 46 {
		return "软件工程(VR与AI技术)"
	}
	return "虚拟现实技术"
}

// jwcRows builds the 48 data rows of the real sample shape with synthetic ids
// and names.
func jwcRows() [][]any {
	rows := make([][]any, 0, 48)
	for n := 1; n <= 48; n++ {
		rows = append(rows, []any{
			studentID(n), "学生" + twoDigits(n), "虚拟现实（VR）现代产业学院",
			jwcMajor(n), jwcClass(n), "2026-09-01", "2026", "10421", "江西财经大学",
		})
	}
	return rows
}

func twoDigits(n int) string {
	digits := []byte("00")
	digits[0] = byte('0' + n/10)
	digits[1] = byte('0' + n%10)
	return string(digits)
}

// jwcWorkbook renders the real sample shape: one sheet named 班级名册.
func jwcWorkbook(t *testing.T) []byte {
	t.Helper()
	rows := append([][]any{jwcHeader()}, jwcRows()...)
	return buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
}

// parseJWC is the shared JWC entry point used by the tests below.
func parseJWC(t *testing.T, fileName string, data []byte) ([]domain.RosterRow, error) {
	t.Helper()
	parser, err := For(domain.RosterSourceJWC)
	if err != nil {
		t.Fatalf("For(JWC): %v", err)
	}
	return parser.Parse("ADMIN", fileName, data)
}

// TestJWCParsesRealStructure covers 00 §8.5 #1: 48 rows, four classes with the
// real counts, and the first/last spreadsheet row numbers.
func TestJWCParsesRealStructure(t *testing.T) {
	t.Parallel()
	rows, err := parseJWC(t, "2026VR1班学生名单_161006966.xlsx", jwcWorkbook(t))
	if err != nil {
		t.Fatalf("parse JWC workbook: %v", err)
	}
	if len(rows) != 48 {
		t.Fatalf("rows = %d, want 48", len(rows))
	}
	if rows[0].RowNo != 2 || rows[len(rows)-1].RowNo != 49 {
		t.Fatalf("row numbers = %d..%d, want 2..49", rows[0].RowNo, rows[len(rows)-1].RowNo)
	}
	counts := make(map[string]int, 4)
	for _, row := range rows {
		counts[row.ClassName]++
	}
	want := map[string]int{
		"虚拟现实技术261":        19,
		"虚拟现实技术262":        16,
		"虚拟现实技术263":        11,
		"软件工程(VR与AI技术)261": 2,
	}
	for class, count := range want {
		if counts[class] != count {
			t.Errorf("class %q count = %d, want %d", class, counts[class], count)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("classes = %v, want %v", counts, want)
	}
	if rows[0].College != "虚拟现实（VR）现代产业学院" || rows[0].Major != "虚拟现实技术" {
		t.Errorf("row0 college/major = %q/%q", rows[0].College, rows[0].Major)
	}
	if rows[0].SourceRow["学号/工号"] != studentID(1) || rows[0].SourceRow["学校"] != "江西财经大学" {
		t.Errorf("source row = %v", rows[0].SourceRow)
	}
}

// TestJWCHeaderRenamedAndReordered covers 00 §8.5 #2: aliases 学号/工号 and 院系
// resolve, and a different column order still maps correctly.
func TestJWCHeaderRenamedAndReordered(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		{"姓名", "班级名称", "学号", "专业名称", "学院"},
		{"张三", "软件工程251", "2202506853", "软件工程", "信息学院"},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	parsed, err := parseJWC(t, "reordered.xlsx", data)
	if err != nil {
		t.Fatalf("parse reordered header: %v", err)
	}
	if len(parsed) != 1 {
		t.Fatalf("rows = %d, want 1", len(parsed))
	}
	row := parsed[0]
	if row.StudentID != "2202506853" || row.Name != "张三" || row.ClassName != "软件工程251" {
		t.Fatalf("row = %+v", row)
	}
	if row.College != "信息学院" || row.Major != "软件工程" {
		t.Fatalf("college/major = %q/%q", row.College, row.Major)
	}
}

// TestJWCHeaderAfterTitleRow covers 00 §8.5 #3: a report title above the header
// must not break header detection.
func TestJWCHeaderAfterTitleRow(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		{"2026级虚拟现实技术班级名册"},
		jwcHeader(),
		{studentID(1), "学生01", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "2026-09-01", "2026", "10421", "江西财经大学"},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	parsed, err := parseJWC(t, "title.xlsx", data)
	if err != nil {
		t.Fatalf("parse with title row: %v", err)
	}
	if len(parsed) != 1 || parsed[0].RowNo != 3 {
		t.Fatalf("rows = %+v, want 1 row at spreadsheet line 3", parsed)
	}
}

// TestJWCHeaderInSecondSheet covers multi-sheet workbooks: a note sheet without
// a header must not stop the search.
func TestJWCHeaderInSecondSheet(t *testing.T) {
	t.Parallel()
	roster := append([][]any{jwcHeader()}, jwcRows()...)
	data := buildWorkbook(t,
		sheetFixture{name: "说明", rows: [][]any{{"本表由教务处导出"}}},
		sheetFixture{name: "班级名册", rows: roster},
	)
	parsed, err := parseJWC(t, "multi-sheet.xlsx", data)
	if err != nil {
		t.Fatalf("parse multi-sheet workbook: %v", err)
	}
	if len(parsed) != 48 {
		t.Fatalf("rows = %d, want 48", len(parsed))
	}
}

// TestJWCMissingRequiredColumn covers 00 §8.5 #4.
func TestJWCMissingRequiredColumn(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		{"学号/工号", "姓名", "院系", "专业"},
		{"2202506853", "张三", "信息学院", "软件工程"},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	_, err := parseJWC(t, "missing-class.xlsx", data)
	if err == nil {
		t.Fatal("missing 班级 column was accepted")
	}
	code, ok := domain.CodeOf(err)
	if !ok || code != domain.CodeUnprocessable {
		t.Fatalf("code = %q/%v, want UNPROCESSABLE (err=%v)", code, ok, err)
	}
	for _, want := range []string{"缺少必需列", "班级", "missing-class.xlsx"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
}

// TestJWCMissingHeader covers a workbook without any header-like row.
func TestJWCMissingHeader(t *testing.T) {
	t.Parallel()
	rows := [][]any{{"2202506853", "张三", "信息学院", "软件工程", "软件工程251"}}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	_, err := parseJWC(t, "no-header.xlsx", data)
	if err == nil {
		t.Fatal("headerless workbook was accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	for _, want := range []string{"未找到表头行", "班级名册", "no-header.xlsx"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
}

// TestJWCDuplicateColumn covers a header that names the same field twice.
func TestJWCDuplicateColumn(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		{"学号/工号", "姓名", "班级", "班级名称"},
		{"2202506853", "张三", "软件工程251", "软件工程251"},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	_, err := parseJWC(t, "duplicate-header.xlsx", data)
	if err == nil {
		t.Fatal("duplicate header column was accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	if !strings.Contains(err.Error(), "表头重复") {
		t.Errorf("error = %q, want a duplicate-header reason", err)
	}
}

// TestJWCDuplicateStudentID covers 00 §8.5 #5: the batch is rejected with both
// row numbers.
func TestJWCDuplicateStudentID(t *testing.T) {
	t.Parallel()
	rows := append([][]any{jwcHeader()}, jwcRows()...)
	rows = append(rows, jwcRows()[0]) // second copy of the first student
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	_, err := parseJWC(t, "duplicate-student.xlsx", data)
	if err == nil {
		t.Fatal("duplicate student id was accepted")
	}
	message := err.Error()
	for _, want := range []string{"重复", "第 2 行", "第 50 行"} {
		if !strings.Contains(message, want) {
			t.Errorf("error %q must contain %q", message, want)
		}
	}
}

// TestJWCBlankRowSkipped covers 00 §8.5 #6: blank rows are skipped and later
// rows keep their spreadsheet line numbers.
func TestJWCBlankRowSkipped(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		jwcHeader(),
		{studentID(1), "学生01", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "", "", "", ""},
		{},
		{studentID(2), "学生02", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术262", "", "", "", ""},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	parsed, err := parseJWC(t, "blank-row.xlsx", data)
	if err != nil {
		t.Fatalf("parse with blank row: %v", err)
	}
	if len(parsed) != 2 {
		t.Fatalf("rows = %d, want 2", len(parsed))
	}
	if parsed[0].RowNo != 2 || parsed[1].RowNo != 4 {
		t.Fatalf("row numbers = %d/%d, want 2/4", parsed[0].RowNo, parsed[1].RowNo)
	}
}

// TestJWCNumericStudentIDIsRejected covers 00 §8.5 #7: a numeric cell drops the
// leading zero; the parser must explain the Excel behavior instead of guessing.
func TestJWCNumericStudentIDIsRejected(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		jwcHeader(),
		{256853, "张三", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "", "", "", ""},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	_, err := parseJWC(t, "numeric-id.xlsx", data)
	if err == nil {
		t.Fatal("numeric student id was accepted")
	}
	code, ok := domain.CodeOf(err)
	if !ok || code != domain.CodeUnprocessable {
		t.Fatalf("code = %q/%v, want UNPROCESSABLE (err=%v)", code, ok, err)
	}
	for _, want := range []string{"第 2 行", "文本格式"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
}

// TestJWCNumericTenDigitStudentIDIsAccepted makes sure the numeric check only
// fires when digits were actually lost.
func TestJWCNumericTenDigitStudentIDIsAccepted(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		jwcHeader(),
		{2202506853, "张三", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "", "", "", ""},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	parsed, err := parseJWC(t, "numeric-10.xlsx", data)
	if err != nil {
		t.Fatalf("10-digit numeric id must be accepted: %v", err)
	}
	if len(parsed) != 1 || parsed[0].StudentID != "2202506853" {
		t.Fatalf("rows = %+v", parsed)
	}
}

// TestJWCNormalizesHeaderNoise covers line breaks, tabs and full-width spaces in
// header cells.
func TestJWCNormalizesHeaderNoise(t *testing.T) {
	t.Parallel()
	rows := [][]any{
		{"学号/工号\n", "姓名\t", "班\u3000级", "院系"},
		{"0256853", "张三", "软件工程251", "信息学院"},
	}
	data := buildWorkbook(t, sheetFixture{name: "班级名册", rows: rows})
	parsed, err := parseJWC(t, "noisy-header.xlsx", data)
	if err != nil {
		t.Fatalf("parse noisy header: %v", err)
	}
	if len(parsed) != 1 || parsed[0].StudentID != "2202506853" || parsed[0].ClassName != "软件工程251" {
		t.Fatalf("rows = %+v", parsed)
	}
}

// TestJWCRejectsNonXLSX covers 00 §8.5 #9: JWC accepts only xlsx.
func TestJWCRejectsNonXLSX(t *testing.T) {
	t.Parallel()
	for _, fileName := range []string{"roster.csv", "roster.xls", "roster"} {
		_, err := parseJWC(t, fileName, []byte("学号,姓名,班级\n"))
		var mediaTypeErr *UnsupportedMediaTypeError
		if !errors.As(err, &mediaTypeErr) {
			t.Fatalf("Parse(%q) err = %T (%v), want *UnsupportedMediaTypeError", fileName, err, err)
		}
	}
}

// TestJWCEmptyAndHeaderOnly covers the empty workbook and header-only shapes
// (the contract allows 400/422 for both).
func TestJWCEmptyAndHeaderOnly(t *testing.T) {
	t.Parallel()
	if _, err := parseJWC(t, "empty.xlsx", nil); err == nil {
		t.Fatal("empty file was accepted")
	}
	headerOnly := buildWorkbook(t, sheetFixture{name: "班级名册", rows: [][]any{jwcHeader()}})
	_, err := parseJWC(t, "header-only.xlsx", headerOnly)
	if err == nil {
		t.Fatal("header-only workbook was accepted")
	}
	if !strings.Contains(err.Error(), "没有数据行") {
		t.Errorf("error = %q, want a no-data-row reason", err)
	}
}

// TestTemplateMapsReorderedColumns covers the template path moving from column
// positions to header names: a reordered template must import correctly.
func TestTemplateMapsReorderedColumns(t *testing.T) {
	t.Parallel()
	template, err := For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	rows, err := template.Parse("ADMIN", "reordered.csv", []byte("姓名,班级,学号\n张三,软件工程251,0256853\n"))
	if err != nil {
		t.Fatalf("parse reordered template: %v", err)
	}
	if len(rows) != 1 || rows[0].StudentID != "2202506853" || rows[0].Name != "张三" || rows[0].ClassName != "软件工程251" {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestTemplateRequiresHeader covers the deliberate behavior change: the template
// layout is mapped by header name, so a file without a header is rejected
// instead of being silently read by column position.
func TestTemplateRequiresHeader(t *testing.T) {
	t.Parallel()
	template, err := For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	_, err = template.Parse("ADMIN", "headerless.csv", []byte("0256853,张三,信息学院,软件工程,软件工程251\n"))
	if err == nil {
		t.Fatal("headerless template was accepted")
	}
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
		t.Fatalf("code = %q/%v, want UNPROCESSABLE", code, ok)
	}
	for _, want := range []string{"未找到表头行", "模板首行", "headerless.csv"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
}

// TestForRejectsUnknownSource pins the parser seam: only the two domain source
// values are accepted (the import use case validates first; a programmatic
// caller must not silently fall back to the template layout).
func TestForRejectsUnknownSource(t *testing.T) {
	t.Parallel()
	if _, err := For("OTHER"); err == nil {
		t.Fatal("For(OTHER) must fail")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeInvalidArgument {
		t.Fatalf("For(OTHER) code = %q/%v, want INVALID_ARGUMENT", code, ok)
	}
	if _, err := For(""); err == nil {
		t.Fatal("For(\"\") must fail: ValidateRosterSource defaults it before For")
	}
	for _, source := range []string{domain.RosterSourceTemplate, domain.RosterSourceJWC} {
		if _, err := For(source); err != nil {
			t.Fatalf("For(%q): %v", source, err)
		}
	}
}
