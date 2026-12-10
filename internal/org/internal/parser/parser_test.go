package parser

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"

	"jufe-algo/internal/org/internal/domain"
)

func TestParseCSVBasicAndBOM(t *testing.T) {
	t.Parallel()
	content := "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n2202506854,李四,信息学院,软件工程,软件工程251\n"
	tests := []struct {
		name string
		data []byte
	}{
		{name: "plain utf8", data: []byte(content)},
		{name: "utf8 bom", data: append([]byte{0xEF, 0xBB, 0xBF}, []byte(content)...)},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, err := parseTemplate(t, "ADMIN", "roster.csv", tc.data)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(rows) != 2 {
				t.Fatalf("rows = %d, want 2", len(rows))
			}
			if rows[0].StudentID != "2202506853" || rows[0].Name != "张三" || rows[0].ClassName != "软件工程251" {
				t.Fatalf("row0 = %+v", rows[0])
			}
			if rows[0].RowNo != 2 {
				t.Fatalf("row0 RowNo = %d, want 2 (header is line 1)", rows[0].RowNo)
			}
			if rows[0].SourceRow["学号"] != "0256853" {
				t.Fatalf("source row = %+v", rows[0].SourceRow)
			}
		})
	}
}

func TestParseCSVGBK(t *testing.T) {
	t.Parallel()
	utf8Content := "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n"
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(utf8Content))
	if err != nil {
		t.Fatalf("encode gbk: %v", err)
	}
	rows, err := parseTemplate(t, "ADMIN", "roster.csv", gbk)
	if err != nil {
		t.Fatalf("Parse GBK: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "张三" || rows[0].College != "信息学院" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestParseXLSX(t *testing.T) {
	t.Parallel()
	data := buildXLSX(t, [][]string{
		{"学号", "姓名", "学院", "专业", "班级"},
		{"0256853", "张三", "信息学院", "软件工程", "软件工程251"},
		{"2202506854", "李四", "信息学院", "软件工程", "软件工程252"},
	})
	rows, err := parseTemplate(t, "ADMIN", "roster.xlsx", data)
	if err != nil {
		t.Fatalf("Parse xlsx: %v", err)
	}
	if len(rows) != 2 || rows[1].StudentID != "2202506854" || rows[1].RowNo != 3 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestParseElectiveLayout(t *testing.T) {
	t.Parallel()
	content := "学号,姓名,班级\n0256853,张三,算法选班A\n"
	rows, err := parseTemplate(t, "ELECTIVE", "elective.csv", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if rows[0].ClassName != "算法选班A" || rows[0].College != "" {
		t.Fatalf("row = %+v", rows[0])
	}
}

func TestParseRejectsDuplicateStudentIDsWithRows(t *testing.T) {
	t.Parallel()
	content := "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n2202506853,张三2,信息学院,软件工程,软件工程251\n"
	_, err := parseTemplate(t, "ADMIN", "dup.csv", []byte(content))
	if err == nil {
		t.Fatal("duplicate student ids accepted")
	}
	if !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("error should name both row numbers: %v", err)
	}
}

func TestParseRejectsBadRowsWithLineNumbers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		wantRow string
	}{
		{name: "short student id", content: "学号,姓名,学院,专业,班级\n123,张三,信息学院,软件工程,软件工程251\n", wantRow: "第 2 行"},
		{name: "empty name", content: "学号,姓名,学院,专业,班级\n0256853,,信息学院,软件工程,软件工程251\n", wantRow: "第 2 行"},
		{name: "empty class", content: "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,\n", wantRow: "第 2 行"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseTemplate(t, "ADMIN", "bad.csv", []byte(tc.content))
			if err == nil {
				t.Fatal("bad row accepted")
			}
			if !strings.Contains(err.Error(), tc.wantRow) || !strings.Contains(err.Error(), "bad.csv") {
				t.Fatalf("error = %v, want file+row", err)
			}
			// 异常行是「语法正确、语义不可处理」→ 422 UNPROCESSABLE
			// （private.yaml#postRosterImport / ADR-011），不是 400。
			if code, ok := domain.CodeOf(err); !ok || code != domain.CodeUnprocessable {
				t.Fatalf("code = %q/%v, want UNPROCESSABLE", code, ok)
			}
		})
	}
}

func TestParseRejectsOversizeAndTooManyRows(t *testing.T) {
	t.Parallel()
	big := make([]byte, domain.MaxRosterFileBytes+1)
	if _, err := parseTemplate(t, "ADMIN", "big.csv", big); err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("oversize error = %v", err)
	}
	var lines strings.Builder
	lines.WriteString("学号,姓名,学院,专业,班级\n")
	for i := 0; i <= domain.MaxRosterRows; i++ {
		lines.WriteString("220250")
		lines.WriteString(pad4(i))
		lines.WriteString(",张三,信息学院,软件工程,软件工程251\n")
	}
	if _, err := parseTemplate(t, "ADMIN", "many.csv", []byte(lines.String())); err == nil || !strings.Contains(err.Error(), "2000") {
		t.Fatalf("row-limit error = %v", err)
	}
}

func TestParseRejectsUnknownExtensionAndEmpty(t *testing.T) {
	t.Parallel()
	if _, err := parseTemplate(t, "ADMIN", "roster.txt", []byte("x")); err == nil {
		t.Fatal("unknown extension accepted")
	}
	if _, err := parseTemplate(t, "ADMIN", "roster.csv", nil); err == nil {
		t.Fatal("empty file accepted")
	}
	if _, err := parseTemplate(t, "OTHER", "roster.csv", []byte("a")); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestParseCSVMalformedQuotes(t *testing.T) {
	t.Parallel()
	if _, err := parseTemplate(t, "ADMIN", "broken.csv", []byte("学号,姓名\n\"unterminated,张三\n")); err == nil {
		t.Fatal("malformed csv accepted")
	}
}

// parseTemplate is the TEMPLATE entry point the pre-source tests were written
// against; the package now picks a layout per source.
func parseTemplate(t *testing.T, kind, fileName string, data []byte) ([]domain.RosterRow, error) {
	t.Helper()
	parser, err := For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	return parser.Parse(kind, fileName, data)
}

func buildXLSX(t *testing.T, rows [][]string) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := f.GetSheetName(0)
	for r, row := range rows {
		for c, cell := range row {
			axis, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				t.Fatalf("cell name: %v", err)
			}
			if err := f.SetCellValue(sheet, axis, cell); err != nil {
				t.Fatalf("set cell: %v", err)
			}
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("write xlsx: %v", err)
	}
	return buf.Bytes()
}

func pad4(n int) string {
	s := []byte("0000")
	for i := 3; i >= 0 && n > 0; i-- {
		s[i] = byte('0' + n%10)
		n /= 10
	}
	return string(s)
}

var _ = bytes.Equal
var _ = errors.Is
