package parser_test

// E 组 — 名单解析（《班级与名单》 #1、《数据长什么样》）：xlsx/csv、BOM/GBK、5MB/2000 行上限、
// 重复学号整批拒绝（带行号）、7 位学号归一 10 位。
//
// 放在包旁边的原因同 domain 规则测试：internal/org/internal/parser 受 Go internal 规则
// 约束；本文件仍是外部测试包 parser_test，只调 Parse 这一公开入口。

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
)

const header = "学号,姓名,学院,专业,班级\n"

// parseTemplate is the TEMPLATE entry point these tests were written against.
func parseTemplate(t *testing.T, kind, fileName string, data []byte) ([]domain.RosterRow, error) {
	t.Helper()
	p, err := parser.For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	return p.Parse(kind, fileName, data)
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

// TestE01ParseCSVWithBOM 覆盖 BOM 兼容（正例）。
func TestE01ParseCSVWithBOM(t *testing.T) {
	data := csvPayload(header, "0256853,张三,信息,计科,计算机2301")
	rows, err := parseTemplate(t, "ADMIN", "roster.csv", data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].StudentID != "2202506853" {
		t.Errorf("7-digit id must be normalized to canonical 10, got %q", rows[0].StudentID)
	}
	if rows[0].ClassName != "计算机2301" {
		t.Errorf("class = %q", rows[0].ClassName)
	}
	// 行号是 1-based 文件行，表头占第 1 行，数据从第 2 行开始。
	if rows[0].RowNo != 2 {
		t.Errorf("row no = %d, want 2 (header is line 1)", rows[0].RowNo)
	}
}

// TestE01ParseGBK 覆盖 GBK 编码（Excel 中文默认导出的旧格式）。
func TestE01ParseGBK(t *testing.T) {
	// "学号,姓名,学院,专业,班级\n0256853,张三,信息,计科,计算机2301"
	gbk := []byte{
		0xD1, 0xA7, 0xBA, 0xC5, ',', 0xD0, 0xD5, 0xC3, 0xFB, ',', 0xD0, 0xC5, 0xCF, 0xA2, ',',
		0xBC, 0xC6, 0xBF, 0xC6, ',', 0xB0, 0xE0, 0xBC, 0xB6, '\n',
		'0', '2', '5', '6', '8', '5', '3', ',',
		0xD5, 0xC5, 0xC8, 0xFD, ',', // 张三
		0xD0, 0xC5, 0xCF, 0xA2, ',', // 信息
		0xBC, 0xC6, 0xBF, 0xC6, ',', // 计科
		0xBC, 0xC6, 0xCB, 0xE3, 0xBB, 0xFA, '2', '3', '0', '1', '\n', // 计算机2301
	}
	rows, err := parseTemplate(t, "ADMIN", "roster.csv", gbk)
	if err != nil {
		t.Fatalf("GBK Parse: %v", err)
	}
	if len(rows) != 1 || rows[0].StudentID != "2202506853" {
		t.Fatalf("GBK rows = %+v", rows)
	}
	if !utf8.ValidString(rows[0].Name) || rows[0].Name != "张三" {
		t.Errorf("GBK name decoded as %q, want 张三", rows[0].Name)
	}
}

// TestE01RejectUnsupportedExtension 覆盖只接受 .xlsx/.csv，且返回 415 语义错误
// （R43：HTTP 层映射为 UNSUPPORTED_MEDIA_TYPE，而不是 400）。
func TestE01RejectUnsupportedExtension(t *testing.T) {
	for _, fileName := range []string{"roster.txt", "roster", "roster.xls"} {
		_, err := parseTemplate(t, "ADMIN", fileName, []byte("x"))
		var mediaTypeErr *parser.UnsupportedMediaTypeError
		if !errors.As(err, &mediaTypeErr) {
			t.Fatalf("Parse(%q) err = %T (%v), want *parser.UnsupportedMediaTypeError", fileName, err, err)
		}
		if mediaTypeErr.FileName != fileName {
			t.Fatalf("Parse(%q) FileName = %q", fileName, mediaTypeErr.FileName)
		}
	}
}

// TestE03DuplicateStudentIDsWithRowNumbers 覆盖 08:125「重复学号整批拒绝并给行号」。
func TestE03DuplicateStudentIDsWithRowNumbers(t *testing.T) {
	data := csvPayload(header,
		"2202506853,张三,信息,计科,A",
		"2202506853,张三,信息,计科,B",
	)
	_, err := parseTemplate(t, "ADMIN", "roster.csv", data)
	if err == nil {
		t.Fatalf("duplicate student ids must reject the whole batch")
	}
	msg := err.Error()
	for _, want := range []string{"2202506853", "2", "3"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error must mention %q (row numbers are how operators fix the file), got %q", want, msg)
		}
	}
}

// TestE02RowLimit 覆盖 2000 行上限（边界：2000 通过、2001 拒绝）。
func TestE02RowLimit(t *testing.T) {
	build := func(n int) []byte {
		lines := make([]string, 0, n)
		for i := 0; i < n; i++ {
			// 学号必须唯一且规范：2202500000 + i（保持 10 位）
			id := "22025" + pad5(i)
			lines = append(lines, id+",学生"+pad5(i)+",信息,计科,A")
		}
		return csvPayload(header, lines...)
	}
	if rows, err := parseTemplate(t, "ADMIN", "roster.csv", build(domain.MaxRosterRows)); err != nil {
		t.Fatalf("exactly %d rows must pass: %v", domain.MaxRosterRows, err)
	} else if len(rows) != domain.MaxRosterRows {
		t.Fatalf("parsed %d rows, want %d", len(rows), domain.MaxRosterRows)
	}
	if _, err := parseTemplate(t, "ADMIN", "roster.csv", build(domain.MaxRosterRows+1)); err == nil {
		t.Fatalf("%d rows must be rejected (《班级与名单》 #1)", domain.MaxRosterRows+1)
	}
}

// pad5 renders i as 5 digits (keeps the canonical student id shape).
func pad5(i int) string {
	s := "00000"
	digits := []byte(s)
	for pos := 4; pos >= 0 && i > 0; pos-- {
		digits[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(digits)
}

// TestE02FileSizeLimit 覆盖 5MB 上限（便宜拒绝，不该进解码）。
func TestE02FileSizeLimit(t *testing.T) {
	big := bytes.Repeat([]byte("a"), domain.MaxRosterFileBytes+1)
	if _, err := parseTemplate(t, "ADMIN", "roster.csv", big); err == nil {
		t.Fatalf(">5MB file must be rejected before decoding")
	}
	if _, err := parseTemplate(t, "ADMIN", "roster.csv", nil); err == nil {
		t.Fatalf("empty file must be rejected")
	}
}

// TestE07InvalidRowReportsFileAndRow 覆盖「非法行号定位」：错误必须带文件名与行号。
func TestE07InvalidRowReportsFileAndRow(t *testing.T) {
	data := csvPayload(header,
		"2202506853,张三,信息,计科,A",
		"1256853,李四,信息,计科,A", // 7 位不以 0 开头
	)
	_, err := parseTemplate(t, "ADMIN", "2026级名单.csv", data)
	if err == nil {
		t.Fatalf("invalid student id must fail the batch")
	}
	msg := err.Error()
	if !strings.Contains(msg, "2026级名单.csv") {
		t.Errorf("error must name the file, got %q", msg)
	}
	if !strings.Contains(msg, "3") {
		t.Errorf("error must carry the 1-based row number (line 3), got %q", msg)
	}
}

// TestE01CSVQuoting 覆盖 CSV 引号/逗号语义（姓名里带逗号不应串列）。
func TestE01CSVQuoting(t *testing.T) {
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
