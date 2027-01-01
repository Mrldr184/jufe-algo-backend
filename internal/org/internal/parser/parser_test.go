package parser

// 名单解析（《班级与名单》 #1、《数据长什么样》）：xlsx/csv、BOM/GBK、5MB/2000 行上限、
// 重复学号整批拒绝（带行号）、7 位学号归一 10 位、CSV 引号与表头映射。

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"jufe-algo/internal/org/internal/domain"
)

const header = "学号,姓名,学院,专业,班级\n"

func TestParseCSVBasicAndBOM(t *testing.T) {
	t.Parallel()
	content := "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,软件工程251\n2202506854,李四,信息学院,软件工程,软件工程251\n"
	tests := []struct {
		name      string
		data      []byte
		wantRows  int
		wantClass string
	}{
		{name: "plain utf8", data: []byte(content), wantRows: 2, wantClass: "软件工程251"},
		{name: "utf8 bom", data: append([]byte{0xEF, 0xBB, 0xBF}, []byte(content)...), wantRows: 2, wantClass: "软件工程251"},
		{name: "bom payload", data: csvPayload(header, "0256853,张三,信息,计科,计算机2301"), wantRows: 1, wantClass: "计算机2301"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, err := parseTemplate(t, "ADMIN", "roster.csv", tc.data)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if len(rows) != tc.wantRows {
				t.Fatalf("rows = %d, want %d", len(rows), tc.wantRows)
			}
			if rows[0].StudentID != "2202506853" || rows[0].Name != "张三" || rows[0].ClassName != tc.wantClass {
				t.Fatalf("row0 = %+v, want canonical 10-digit id, 张三, class %q", rows[0], tc.wantClass)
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
	if len(rows) != 1 || rows[0].StudentID != "2202506853" || rows[0].Name != "张三" || rows[0].College != "信息学院" {
		t.Fatalf("rows = %+v", rows)
	}
	if !utf8.ValidString(rows[0].Name) {
		t.Errorf("GBK name decoded as invalid utf8 %q", rows[0].Name)
	}
}

func TestParseXLSX(t *testing.T) {
	t.Parallel()
	data := buildWorkbook(t, sheetFixture{name: "Sheet1", rows: [][]any{
		{"学号", "姓名", "学院", "专业", "班级"},
		{"0256853", "张三", "信息学院", "软件工程", "软件工程251"},
		{"2202506854", "李四", "信息学院", "软件工程", "软件工程252"},
	}})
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
	for _, want := range []string{"2202506853", "3", "2"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error must mention %q, got %v", want, err)
		}
	}
}

func TestParseRejectsBadRowsWithLineNumbers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileName string
		content  string
		wantRow  string
	}{
		{name: "short student id", fileName: "bad.csv", content: "学号,姓名,学院,专业,班级\n123,张三,信息学院,软件工程,软件工程251\n", wantRow: "第 2 行"},
		{name: "empty name", fileName: "bad.csv", content: "学号,姓名,学院,专业,班级\n0256853,,信息学院,软件工程,软件工程251\n", wantRow: "第 2 行"},
		{name: "empty class", fileName: "bad.csv", content: "学号,姓名,学院,专业,班级\n0256853,张三,信息学院,软件工程,\n", wantRow: "第 2 行"},
		{
			name: "invalid 7-digit id on line 3", fileName: "2026级名单.csv",
			content: header + "2202506853,张三,信息,计科,A\n1256853,李四,信息,计科,A\n",
			wantRow: "第 3 行",
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseTemplate(t, "ADMIN", tc.fileName, []byte(tc.content))
			if err == nil {
				t.Fatal("bad row accepted")
			}
			if !strings.Contains(err.Error(), tc.wantRow) || !strings.Contains(err.Error(), tc.fileName) {
				t.Fatalf("error = %v, want file %q + row %q", err, tc.fileName, tc.wantRow)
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
	big := bytes.Repeat([]byte("a"), domain.MaxRosterFileBytes+1)
	if _, err := parseTemplate(t, "ADMIN", "big.csv", big); err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("oversize error = %v", err)
	}
	build := func(n int) []byte {
		lines := make([]string, 0, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("22025%05d", i)
			lines = append(lines, id+fmt.Sprintf(",学生%05d,信息,计科,A", i))
		}
		return csvPayload(header, lines...)
	}
	if rows, err := parseTemplate(t, "ADMIN", "roster.csv", build(domain.MaxRosterRows)); err != nil {
		t.Fatalf("exactly %d rows must pass: %v", domain.MaxRosterRows, err)
	} else if len(rows) != domain.MaxRosterRows {
		t.Fatalf("parsed %d rows, want %d", len(rows), domain.MaxRosterRows)
	}
	if _, err := parseTemplate(t, "ADMIN", "many.csv", build(domain.MaxRosterRows+1)); err == nil || !strings.Contains(err.Error(), "2000") {
		t.Fatalf("%d rows must be rejected with the 2000-row reason: %v", domain.MaxRosterRows+1, err)
	}
}

func TestParseRejectsUnknownExtensionAndEmpty(t *testing.T) {
	t.Parallel()
	for _, fileName := range []string{"roster.txt", "roster", "roster.xls"} {
		_, err := parseTemplate(t, "ADMIN", fileName, []byte("x"))
		var mediaTypeErr *UnsupportedMediaTypeError
		if !errors.As(err, &mediaTypeErr) {
			t.Fatalf("Parse(%q) err = %T (%v), want *UnsupportedMediaTypeError (HTTP 415)", fileName, err, err)
		}
		if mediaTypeErr.FileName != fileName {
			t.Fatalf("Parse(%q) FileName = %q", fileName, mediaTypeErr.FileName)
		}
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

// TestParseCSVQuoting covers CSV quoting/commas (a comma inside the name must
// not shift columns).
func TestParseCSVQuoting(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"学号", "姓名", "学院", "专业", "班级"})
	_ = w.Write([]string{"0256853", "张三,三", "信息", "计科", "计算机2301"})
	w.Flush()
	rows, err := parseTemplate(t, "ADMIN", "roster.csv", buf.Bytes())
	if err != nil {
		t.Fatalf("quoted csv Parse: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "张三,三" {
		t.Fatalf("quoted field parsed as %+v", rows)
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

// csvPayload builds a UTF-8 csv body with the given data lines (already comma-joined).
func csvPayload(prefix string, lines ...string) []byte {
	var b bytes.Buffer
	b.WriteByte(0xEF) // UTF-8 BOM, as exported by Excel
	b.WriteByte(0xBB)
	b.WriteByte(0xBF)
	b.WriteString(prefix)
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.Bytes()
}
