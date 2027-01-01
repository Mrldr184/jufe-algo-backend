// Package filefmt 提供历史做题记录导出文件的纯格式化核心。
//
// 本包只做字节级格式与落盘：固定 6 列、UTF-8 BOM、RFC 4180 转义、公式注入防护、
// 文件名 / Content-Disposition / ZIP 命名与 ZIP 原子替换。不读数据库、不读环境变量、
// 不读取当前时间；时间与时区一律由调用方显式传入。
package filefmt

import (
	"bufio"
	"io"
	"strings"
	"time"
)

const (
	// bom 是 UTF-8 BOM，CSV/TXT 都写，Excel/WPS 双击不乱码。
	bom = "\xef\xbb\xbf"
	// timeLayout 是提交时间输出格式（Asia/Shanghai，不带时区后缀）。
	timeLayout = "2006-01-02 15:04:05"
	// headerColumns 是固定 6 列。
	headerColumns = 6
)

// headerFields 返回固定 6 列表头；CSV 与 TXT 内容相同，只换分隔符。
func headerFields() [headerColumns]string {
	return [headerColumns]string{"提交时间", "平台", "题号", "题名", "题目链接", "状态"}
}

// Row 是一行导出数据，列顺序与 header 一致。
type Row struct {
	SubmittedAt time.Time
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	Verdict     string
}

// WriteCSV 把 rows 写成 UTF-8 BOM + 6 列表头 + 每行数据（逗号分隔、LF 行尾）。
// loc 用于提交时间格式化；nil 按 UTC 处理。rows 为空时只输出 BOM + 表头。
func WriteCSV(w io.Writer, rows []Row, loc *time.Location) error {
	return writeTable(w, rows, loc, ',')
}

// WriteTXT 与 WriteCSV 相同，但列以 Tab 分隔（TSV）。
func WriteTXT(w io.Writer, rows []Row, loc *time.Location) error {
	return writeTable(w, rows, loc, '\t')
}

func writeTable(w io.Writer, rows []Row, loc *time.Location, sep byte) error {
	if loc == nil {
		loc = time.UTC
	}
	out := bufio.NewWriterSize(w, 64*1024)
	if _, err := out.WriteString(bom); err != nil {
		return err
	}
	if err := writeRecord(out, headerFields(), sep); err != nil {
		return err
	}
	for i := range rows {
		if err := writeRecord(out, rowFields(&rows[i], loc), sep); err != nil {
			return err
		}
	}
	return out.Flush()
}

func rowFields(row *Row, loc *time.Location) [headerColumns]string {
	return [headerColumns]string{
		formatSubmittedAt(row.SubmittedAt, loc),
		row.Platform,
		row.ProblemKey,
		row.ProblemName,
		row.ProblemURL,
		row.Verdict,
	}
}

func formatSubmittedAt(at time.Time, loc *time.Location) string {
	if at.IsZero() {
		return ""
	}
	return at.In(loc).Format(timeLayout)
}

func writeRecord(out *bufio.Writer, fields [headerColumns]string, sep byte) error {
	for i := range fields {
		if i > 0 {
			if err := out.WriteByte(sep); err != nil {
				return err
			}
		}
		if _, err := out.WriteString(escapeField(fields[i], sep)); err != nil {
			return err
		}
	}
	return out.WriteByte('\n')
}

// escapeField 先做公式注入防护，再按 RFC 4180 需要决定是否加引号。
func escapeField(value string, sep byte) string {
	value = SanitizeCell(value)
	if !needsQuote(value, sep) {
		return value
	}
	return "\"" + strings.ReplaceAll(value, "\"", "\"\"") + "\""
}

func needsQuote(value string, sep byte) bool {
	if strings.IndexByte(value, sep) >= 0 || strings.ContainsAny(value, "\r\n") {
		return true
	}
	// TSV 没有规范要求转义裸引号，只有 CSV 的 RFC 4180 要求。
	return sep == ',' && strings.ContainsRune(value, '"')
}

// SanitizeCell 防 CSV/TSV 公式注入：忽略前导空格/Tab/CR/LF 后，若首字符是 = + - @，
// 就在原始值前加单引号。保留原始值（包括前导空白），避免吞掉用户正文。
func SanitizeCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + value
	default:
		return value
	}
}
