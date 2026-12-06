package service

// 导出文件写入（03 §3.4/§4）：6 列固定顺序、UTF-8 BOM、CSV/TXT 共用写入器、文件名清洗、RFC 5987。
//
// 同步单人导出把正文写进内存 []byte 返回（典型几百~两千行，上限 20 万行）；
// 异步 ZIP 复用同一个 exportTableWriter 逐成员写入（PR2），保证两条路径列/编码/BOM 完全一致。

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/problem"
)

const (
	// exportTimeLayout 是提交时间输出格式（Asia/Shanghai，不带时区后缀；03 §4.3）。
	exportTimeLayout = "2006-01-02 15:04:05"
	// exportTimezone 与后端统计口径一致。
	exportTimezone = "Asia/Shanghai"
	// exportBOM 是 UTF-8 BOM（CSV 与 TXT 都写，Excel/WPS 双击不乱码；03 §3.4）。
	exportBOM = "\xEF\xBB\xBF"
	// exportFilenameMaxRunes 是文件名主体长度上限（03 §3.1）。
	exportFilenameMaxRunes = 80
	// exportFlushEveryRows 是流式写出时每多少行 Flush 一次（复用任务 CSV 的 500 行范式）。
	exportFlushEveryRows = 500
)

// exportColumnHeader 是导出固定 6 列（03 §4.1）：提交时间 / 平台 / 题号 / 题名 / 题目链接 / 状态。
var exportColumnHeader = []string{"提交时间", "平台", "题号", "题名", "题目链接", "状态"}

// ExportFile 是同步单人导出的完整文件（已含 BOM、表头与全部行；handler 只写响应头与正文）。
// Rows/Students/Content 来自同一个生成结果，响应头与审计 detail 用同一份计数（03 §6.6）。
type ExportFile struct {
	Filename      string // 学号-姓名.csv（UTF-8，用于 filename*）
	ASCIIFilename string // export-user-<id>.csv（ASCII 兜底，防响应头注入/跨端乱码）
	ContentType   string
	Content       []byte
	Rows          int
	Students      int
	Format        string
}

// ContentDisposition 生成 RFC 5987 响应头：ASCII 兜底 + filename*=UTF-8”。
func (f *ExportFile) ContentDisposition() string {
	if f == nil {
		return ""
	}
	return exportContentDisposition(f.Filename, f.ASCIIFilename)
}

// exportContentDisposition 生成 RFC 5987 Content-Disposition（ASCII 兜底 + filename*=UTF-8 百分号编码）。
// 同步单文件与异步 ZIP 共用，防响应头注入/跨端乱码（03 §3.1）。
func exportContentDisposition(filename, asciiFilename string) string {
	fallback := asciiFilename
	if fallback == "" {
		fallback = "export.csv"
	}
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", fallback, encodeRFC5987(filename))
}

// encodeRFC5987 按 RFC 5987 attr-char 白名单逐字节百分号编码（UTF-8 中文按字节编码）。
//
// 不能直接用 url.PathEscape：它按 path segment 规则放行 @ : = 等字符，而 RFC 5987 的 attr-char
// 只允许 ALPHA / DIGIT / "!" "#" "$" "&" "+" "-" "." "^" "_" ` "|" "~"；
// 其余字符（含空格、/、@、:、=、中文）必须 %XX，否则部分浏览器/代理会截断或乱码文件名。
func encodeRFC5987(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		if isRFC5987AttrChar(c) {
			builder.WriteByte(c)
			continue
		}
		builder.WriteString(fmt.Sprintf("%%%02X", c))
	}
	return builder.String()
}

// isRFC5987AttrChar 判断字节是否属于 RFC 5987 attr-char（ALPHA / DIGIT / 指定符号）。
func isRFC5987AttrChar(c byte) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '&', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

// exportTableWriter 把提交流水写成 CSV/TXT：先写 BOM + 表头，然后逐行写 6 列。
type exportTableWriter struct {
	writer *csv.Writer
	rows   int
}

// newExportTableWriter 创建写入器并写出 UTF-8 BOM + 中文表头；format 只接受 csv/txt。
func newExportTableWriter(w io.Writer, format string) (*exportTableWriter, error) {
	if _, err := io.WriteString(w, exportBOM); err != nil {
		return nil, err
	}
	csvWriter := csv.NewWriter(w)
	// 05 §2 定稿：CSV/TXT 统一 \r\n 行尾（Excel 双击兼容）；TXT 只是把分隔符换成 Tab。
	csvWriter.UseCRLF = true
	if format == ExportFormatTXT {
		csvWriter.Comma = '\t'
	}
	if err := csvWriter.Write(exportColumnHeader); err != nil {
		return nil, err
	}
	csvWriter.Flush()
	if err := csvWriter.Error(); err != nil {
		return nil, err
	}
	return &exportTableWriter{writer: csvWriter}, nil
}

// writeSubmitLog 写一行 6 列；每 500 行 Flush 一次，把错误尽早暴露给调用方。
//
// 题号列必须走 problem.UnifyKey：DB 历史数据里 CF/牛客的 problem_key 可能是「题号+题名」
// （如 "1-A Game"、"21301 牛客练习赛"），直接导出会污染题号列；题名列保持原样（03 §4.1/§4.7）。
func (w *exportTableWriter) writeSubmitLog(row model.SubmitLog) error {
	platform := problem.Platform(row.Platform)
	record := []string{
		safeCSVCell(formatExportTime(row.Time)),
		safeCSVCell(row.Platform),
		safeCSVCell(problem.UnifyKey(platform, row.ProblemKey)),
		safeCSVCell(row.ProblemName),
		safeCSVCell(problem.URL(platform, row.ProblemKey)),
		safeCSVCell(row.Verdict),
	}
	if err := w.writer.Write(record); err != nil {
		return err
	}
	w.rows++
	if w.rows%exportFlushEveryRows == 0 {
		w.writer.Flush()
		return w.writer.Error()
	}
	return nil
}

// close 收尾 Flush。
func (w *exportTableWriter) close() error {
	w.writer.Flush()
	return w.writer.Error()
}

// buildSyncExportFile 生成同步单人导出的完整内容（BOM + 表头 + 全部流水），并回填文件名/计数。
func buildSyncExportFile(member ExportMember, format string, rows []model.SubmitLog) (*ExportFile, error) {
	var buffer bytes.Buffer
	writer, err := newExportTableWriter(&buffer, format)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if err := writer.writeSubmitLog(rows[i]); err != nil {
			return nil, err
		}
	}
	if err := writer.close(); err != nil {
		return nil, err
	}
	return &ExportFile{
		Filename:      buildExportFilename(member, format),
		ASCIIFilename: buildASCIIExportFilename(member, format),
		ContentType:   exportContentType(format),
		Content:       buffer.Bytes(),
		Rows:          writer.rows,
		Students:      1,
		Format:        format,
	}, nil
}

// exportLocation 返回导出统一时区 Asia/Shanghai；tzdata 缺失时固定 +08:00，避免口径漂移。
func exportLocation() *time.Location {
	location, err := time.LoadLocation(exportTimezone)
	if err != nil {
		return time.FixedZone(exportTimezone, 8*60*60)
	}
	return location
}

// formatExportTime 把 TIMESTAMPTZ 转成 Asia/Shanghai 的 YYYY-MM-DD HH:MM:SS。
func formatExportTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(exportLocation()).Format(exportTimeLayout)
}

// exportContentType 返回下载响应 Content-Type。
func exportContentType(format string) string {
	if format == ExportFormatTXT {
		return "text/plain; charset=utf-8"
	}
	return "text/csv; charset=utf-8"
}

// exportFileExt 返回文件扩展名。
func exportFileExt(format string) string {
	if format == ExportFormatTXT {
		return "txt"
	}
	return "csv"
}

// buildExportFilename 生成「学号-姓名.csv」文件名（03 §3.1）：
//   - 学号取 StudentID10，缺失回落 StudentID7；学号为空回落用户名；都缺失用 user-<id>；
//   - 姓名为空时不追加（学号缺失时回落用户名已在 idPart 生效）；
//   - 清洗 \ / : * ? " < > | 与控制字符/CR/LF，trim，主体最多 80 字符。
func buildExportFilename(member ExportMember, format string) string {
	idPart := strings.TrimSpace(member.StudentID)
	if idPart == "" {
		idPart = strings.TrimSpace(member.Username)
	}
	if idPart == "" {
		idPart = fmt.Sprintf("user-%d", member.UserID)
	}
	base := idPart
	if name := strings.TrimSpace(member.Name); name != "" && name != idPart {
		base = idPart + "-" + name
	}
	base = sanitizeExportFilename(base)
	if base == "" {
		base = fmt.Sprintf("user-%d", member.UserID)
	}
	return base + "." + exportFileExt(format)
}

// buildASCIIExportFilename 返回纯 ASCII 兜底文件名（响应头 filename=，不含用户可控字符）。
func buildASCIIExportFilename(member ExportMember, format string) string {
	return fmt.Sprintf("export-user-%d.%s", member.UserID, exportFileExt(format))
}

// buildAsyncZipFilename 生成异步 ZIP 下载名（03 §3.2）：
// <班级名/队名>-历史做题记录-YYYYMMDD.zip（Asia/Shanghai 日期）+ 纯 ASCII 兜底。
func buildAsyncZipFilename(scope, targetName string, targetID int64, now time.Time) (string, string) {
	date := now.In(exportLocation()).Format("20060102")
	base := strings.TrimSpace(targetName)
	if base == "" {
		base = scope
	}
	base = sanitizeExportFilename(base + "-历史做题记录-" + date)
	if base == "" {
		base = fmt.Sprintf("export-%s-%d", scope, targetID)
	}
	return base + ".zip", buildAsyncZipASCIIFilename(scope, targetID, now)
}

// buildAsyncZipASCIIFilename 返回纯 ASCII 兜底 ZIP 文件名（不含任何用户可控字符）。
func buildAsyncZipASCIIFilename(scope string, targetID int64, now time.Time) string {
	if scope == "" {
		scope = "export"
	}
	return fmt.Sprintf("export-%s-%d-%s.zip", scope, targetID, now.In(exportLocation()).Format("20060102"))
}

// uniqueExportEntryName 保证 ZIP 内条目名不重复（重名/缺学号等极端场景）；
// 冲突时追加 -<userId>（仍冲突再追加序号），避免同包条目互相覆盖。
func uniqueExportEntryName(base string, used map[string]struct{}, userID int64, format string) string {
	if _, exists := used[base]; !exists {
		used[base] = struct{}{}
		return base
	}
	ext := "." + exportFileExt(format)
	stem := strings.TrimSuffix(base, ext)
	candidate := fmt.Sprintf("%s-%d%s", stem, userID, ext)
	for suffix := 2; ; suffix++ {
		if _, exists := used[candidate]; !exists {
			used[candidate] = struct{}{}
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d-%d%s", stem, userID, suffix, ext)
	}
}

// sanitizeExportFilename 去掉文件名禁用字符/控制字符/CR/LF，trim 并截断到 80 字符。
func sanitizeExportFilename(raw string) string {
	var builder strings.Builder
	builder.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			continue
		}
		builder.WriteRune(r)
	}
	cleaned := strings.TrimSpace(builder.String())
	if utf8.RuneCountInString(cleaned) > exportFilenameMaxRunes {
		runes := []rune(cleaned)
		cleaned = strings.TrimSpace(string(runes[:exportFilenameMaxRunes]))
	}
	return cleaned
}
