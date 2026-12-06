package service

// 导出写入器/文件名单测（03 §11.1 的 CSV/TXT writer、BOM、文件名清洗用例；不连库）。

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"jufe-algo/app/core_data/internal/data/model"
)

func parseExportDelimited(t *testing.T, content []byte, comma rune) [][]string {
	t.Helper()
	if !bytes.HasPrefix(content, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("缺少 UTF-8 BOM: % x", content[:minInt(len(content), 8)])
	}
	reader := csv.NewReader(bytes.NewReader(content[3:]))
	reader.Comma = comma
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("解析导出内容失败: %v", err)
	}
	return records
}

func writerFixtureRows() []model.SubmitLog {
	return []model.SubmitLog{
		{
			ID: 1, UserID: 1, Platform: "CodeForces", ProblemKey: "1850A",
			ProblemName: "=cmd|' /C calc'!A0", Verdict: "WA",
			Time: time.Date(2026, 3, 12, 12, 10, 41, 0, time.UTC),
		},
		{
			ID: 2, UserID: 1, Platform: "LeetCode", ProblemKey: "two-sum",
			ProblemName: "two-sum 1. 两数之和", Verdict: "AC",
			Time: time.Date(2026, 3, 13, 1, 2, 44, 0, time.UTC),
		},
	}
}

func TestBuildSyncExportFileCSV(t *testing.T) {
	file, err := buildSyncExportFile(ExportMember{UserID: 1, StudentID: "2023001234", Name: "张三"}, ExportFormatCSV, writerFixtureRows())
	if err != nil {
		t.Fatalf("生成 CSV 失败: %v", err)
	}
	if file.Rows != 2 || file.Students != 1 || file.Format != ExportFormatCSV {
		t.Fatalf("Rows/Students/Format = %d/%d/%q", file.Rows, file.Students, file.Format)
	}
	if !strings.Contains(string(file.Content), "\r\n") {
		t.Fatal("CSV 行尾应为 CRLF")
	}
	records := parseExportDelimited(t, file.Content, ',')
	if len(records) != 3 {
		t.Fatalf("CSV 行数（含表头）= %d, want 3", len(records))
	}
	wantHeader := []string{"提交时间", "平台", "题号", "题名", "题目链接", "状态"}
	for i := range wantHeader {
		if records[0][i] != wantHeader[i] {
			t.Fatalf("表头 = %v, want %v", records[0], wantHeader)
		}
	}
	// 时区统一 Asia/Shanghai（UTC 12:10:41 → 北京时间 20:10:41）；公式注入前缀单引号。
	wantRow := []string{
		// 题号列已归一化（problem.UnifyKey）：1850A → 1850-A。
		"2026-03-12 20:10:41", "CodeForces", "1850-A", "'=cmd|' /C calc'!A0",
		"https://codeforces.com/problemset/problem/1850/A", "WA",
	}
	for i := range wantRow {
		if records[1][i] != wantRow[i] {
			t.Fatalf("第一行 = %v, want %v", records[1], wantRow)
		}
	}
	// 力扣导出故意拼接 slug 链接（03 §4.6 与前端任务场景的差异）。
	if records[2][4] != "https://leetcode.cn/problems/two-sum/" {
		t.Fatalf("力扣链接 = %q", records[2][4])
	}
}

func TestBuildSyncExportFileTXT(t *testing.T) {
	file, err := buildSyncExportFile(ExportMember{UserID: 1, Username: "stu1"}, ExportFormatTXT, writerFixtureRows())
	if err != nil {
		t.Fatalf("生成 TXT 失败: %v", err)
	}
	if file.Filename != "stu1.txt" || file.ASCIIFilename != "export-user-1.txt" {
		t.Fatalf("TXT 文件名 = %q / %q", file.Filename, file.ASCIIFilename)
	}
	if file.ContentType != "text/plain; charset=utf-8" {
		t.Fatalf("TXT ContentType = %q", file.ContentType)
	}
	if !strings.Contains(string(file.Content), "\t") {
		t.Fatal("TXT 应用 Tab 分隔")
	}
	records := parseExportDelimited(t, file.Content, '\t')
	if len(records) != 3 || records[0][0] != "提交时间" {
		t.Fatalf("TXT 表头 = %v", records[0])
	}
	if records[1][1] != "CodeForces" {
		t.Fatalf("TXT 第一行 = %v", records[1])
	}
}

func TestBuildSyncExportFileEmpty(t *testing.T) {
	file, err := buildSyncExportFile(ExportMember{UserID: 1, StudentID: "2023001234", Name: "张三"}, ExportFormatCSV, nil)
	if err != nil {
		t.Fatalf("空数据生成失败: %v", err)
	}
	if file.Rows != 0 || file.Students != 1 {
		t.Fatalf("空数据 Rows/Students = %d/%d, want 0/1", file.Rows, file.Students)
	}
	records := parseExportDelimited(t, file.Content, ',')
	if len(records) != 1 {
		t.Fatalf("空数据应只有表头，实际 %d 行", len(records))
	}
	// 空学生文件 = BOM + 表头 + CRLF（保证 ZIP 内文件数 = 成员数，老师对账不漏人）。
	wantContent := "\xEF\xBB\xBF" + strings.Join(exportColumnHeader, ",") + "\r\n"
	if !bytes.Equal(file.Content, []byte(wantContent)) {
		t.Fatalf("空文件内容 = %q", string(file.Content))
	}
}

func TestBuildExportFilename(t *testing.T) {
	tests := []struct {
		name   string
		member ExportMember
		format string
		want   string
	}{
		{"学号+姓名", ExportMember{UserID: 1, StudentID: "2023001234", Name: "张三"}, ExportFormatCSV, "2023001234-张三.csv"},
		{"学号+姓名 TXT", ExportMember{UserID: 1, StudentID: "2023001234", Name: "张三"}, ExportFormatTXT, "2023001234-张三.txt"},
		{"无学号回落用户名", ExportMember{UserID: 2, Username: "zhangsan", Name: "张三"}, ExportFormatCSV, "zhangsan-张三.csv"},
		{"无姓名只学号", ExportMember{UserID: 1, StudentID: "2023001234"}, ExportFormatCSV, "2023001234.csv"},
		{"无姓名回退用户名", ExportMember{UserID: 2, Username: "zhangsan"}, ExportFormatCSV, "zhangsan.csv"},
		{"全部缺失", ExportMember{UserID: 42}, ExportFormatCSV, "user-42.csv"},
		{"姓名等于学号不重复", ExportMember{UserID: 1, StudentID: "2023001234", Name: "2023001234"}, ExportFormatCSV, "2023001234.csv"},
		{"非法字符清洗", ExportMember{UserID: 1, StudentID: "2023/00:12*34", Name: "张<三>|?\""}, ExportFormatCSV, "2023001234-张三.csv"},
		{"控制字符与 CRLF 清洗", ExportMember{UserID: 1, StudentID: "2023001234", Name: "张\r\n三\t"}, ExportFormatCSV, "2023001234-张三.csv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildExportFilename(tt.member, tt.format); got != tt.want {
				t.Fatalf("buildExportFilename(%+v) = %q, want %q", tt.member, got, tt.want)
			}
		})
	}
}

func TestBuildExportFilenameLengthLimit(t *testing.T) {
	longName := strings.Repeat("张", 200)
	got := buildExportFilename(ExportMember{UserID: 1, StudentID: "2023001234", Name: longName}, ExportFormatCSV)
	base := strings.TrimSuffix(got, ".csv")
	if count := utf8.RuneCountInString(base); count > exportFilenameMaxRunes {
		t.Fatalf("文件名主体长度 = %d, want <= %d", count, exportFilenameMaxRunes)
	}
	if !strings.HasSuffix(got, ".csv") {
		t.Fatalf("扩展名丢失: %q", got)
	}
}

func TestExportContentDisposition(t *testing.T) {
	file := &ExportFile{Filename: "2023001234-张三.csv", ASCIIFilename: "export-user-1.csv"}
	disposition := file.ContentDisposition()
	wantPrefix := "attachment; filename=\"export-user-1.csv\"; filename*=UTF-8''"
	if !strings.HasPrefix(disposition, wantPrefix) {
		t.Fatalf("Content-Disposition = %q", disposition)
	}
	if strings.Contains(disposition, "张三") {
		t.Fatalf("filename* 必须 percent-encode，不能出现原始中文: %q", disposition)
	}
	if !strings.Contains(disposition, "%E5%BC%A0%E4%B8%89") {
		t.Fatalf("filename* 缺少 UTF-8 percent-encoding: %q", disposition)
	}
	var nilFile *ExportFile
	if nilFile.ContentDisposition() != "" {
		t.Fatal("nil ExportFile 应返回空 Content-Disposition")
	}
	empty := &ExportFile{Filename: "a.csv"}
	if !strings.Contains(empty.ContentDisposition(), "filename=\"export.csv\"") {
		t.Fatalf("ASCII 兜底 = %q", empty.ContentDisposition())
	}
}

func TestFormatExportTime(t *testing.T) {
	if got := formatExportTime(time.Date(2026, 12, 6, 16, 30, 0, 0, time.UTC)); got != "2026-12-07 00:30:00" {
		t.Fatalf("formatExportTime = %q, want 2026-12-07 00:30:00", got)
	}
	if got := formatExportTime(time.Time{}); got != "" {
		t.Fatalf("零值时间 = %q, want 空串", got)
	}
}

// TestWriteSubmitLogNormalizesProblemKey 覆盖 verifier P1-1：DB 历史 problem_key 是「题号+题名」/
// 未归一形态时，题号列必须输出归一化题号；题名列保持原样；链接列按宽松规则正常拼接。
func TestWriteSubmitLogNormalizesProblemKey(t *testing.T) {
	rows := []model.SubmitLog{
		{ID: 1, UserID: 1, Platform: "CodeForces", ProblemKey: "1-A Game", ProblemName: "A. Theatre Square", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 0, 0, 0, time.UTC)},
		{ID: 2, UserID: 1, Platform: "NowCoder", ProblemKey: "21301 牛客练习赛 1", ProblemName: "A+B", Verdict: "WA", Time: time.Date(2026, 3, 12, 12, 1, 0, 0, time.UTC)},
		{ID: 3, UserID: 1, Platform: "AtCoder", ProblemKey: "abc372_C", ProblemName: "abc372_c", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 2, 0, 0, time.UTC)},
		{ID: 4, UserID: 1, Platform: "LuoGu", ProblemKey: "p1001", ProblemName: "采药", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 3, 0, 0, time.UTC)},
		{ID: 5, UserID: 1, Platform: "QOJ", ProblemKey: "#1000", ProblemName: "A+B Problem", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 4, 0, 0, time.UTC)},
	}
	file, err := buildSyncExportFile(ExportMember{UserID: 1, StudentID: "2023001234", Name: "张三"}, ExportFormatCSV, rows)
	if err != nil {
		t.Fatalf("生成 CSV 失败: %v", err)
	}
	records := parseExportDelimited(t, file.Content, ',')
	if len(records) != len(rows)+1 {
		t.Fatalf("CSV 行数 = %d, want %d", len(records), len(rows)+1)
	}
	tests := []struct {
		row      int
		platform string
		key      string
		name     string
		url      string
	}{
		{1, "CodeForces", "1-A", "A. Theatre Square", "https://codeforces.com/problemset/problem/1/A"},
		{2, "NowCoder", "21301", "A+B", "https://ac.nowcoder.com/acm/problem/21301"},
		{3, "AtCoder", "abc372_c", "abc372_c", "https://atcoder.jp/contests/abc372/tasks/abc372_c"},
		{4, "LuoGu", "P1001", "采药", "https://www.luogu.com.cn/problem/P1001"},
		{5, "QOJ", "1000", "A+B Problem", "https://qoj.ac/problem/1000"},
	}
	for _, tt := range tests {
		record := records[tt.row]
		if record[1] != tt.platform {
			t.Fatalf("第 %d 行平台 = %q, want %q", tt.row, record[1], tt.platform)
		}
		if record[2] != tt.key {
			t.Fatalf("第 %d 行题号 = %q, want %q（必须归一化）", tt.row, record[2], tt.key)
		}
		if record[3] != tt.name {
			t.Fatalf("第 %d 行题名 = %q, want %q（保持原样）", tt.row, record[3], tt.name)
		}
		if record[4] != tt.url {
			t.Fatalf("第 %d 行链接 = %q, want %q", tt.row, record[4], tt.url)
		}
	}
}

func TestEncodeRFC5987(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"空串", "", ""},
		{"attr-char 白名单原样", "abc-123_.~!#$&+^|", "abc-123_.~!#$&+^|"},
		{"空格", "a b", "a%20b"},
		{"斜杠与 @ = :", "a/b@c=d:e", "a%2Fb%40c%3Dd%3Ae"},
		{"中文按 UTF-8 字节编码", "张三", "%E5%BC%A0%E4%B8%89"},
		{"反引号属于 attr-char", "a`b", "a`b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := encodeRFC5987(tt.input); got != tt.want {
				t.Fatalf("encodeRFC5987(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

// TestExportContentDispositionEscapesRFC5987 覆盖 verifier P1-3：@ : = 空格与中文必须 %XX，
// 不能像 url.PathEscape 那样按 path segment 规则放行。
func TestExportContentDispositionEscapesRFC5987(t *testing.T) {
	file := &ExportFile{Filename: "2023001234-张三@a=b:c d.csv", ASCIIFilename: "export-user-1.csv"}
	disposition := file.ContentDisposition()
	wantSuffix := "filename*=UTF-8''2023001234-%E5%BC%A0%E4%B8%89%40a%3Db%3Ac%20d.csv"
	if !strings.Contains(disposition, wantSuffix) {
		t.Fatalf("Content-Disposition = %q, want 含 %q", disposition, wantSuffix)
	}
	if strings.Contains(disposition, "张三") || strings.Contains(disposition, "filename*=UTF-8''2023001234-张三") {
		t.Fatalf("filename* 不能出现原始中文: %q", disposition)
	}
	// 异步 ZIP 下载头复用同一编码函数。
	download := &ExportDownload{Filename: "班级@1=2.zip", ASCIIFilename: "export-class-1.zip"}
	zipDisposition := download.ContentDisposition()
	if !strings.Contains(zipDisposition, "filename*=UTF-8''%E7%8F%AD%E7%BA%A7%401%3D2.zip") {
		t.Fatalf("ZIP Content-Disposition = %q", zipDisposition)
	}
}
