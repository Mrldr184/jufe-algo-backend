package filefmt

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func cst() *time.Location {
	return time.FixedZone("CST", 8*60*60)
}

func TestWriteCSVGolden(t *testing.T) {
	loc := cst()
	rows := []Row{
		{
			SubmittedAt: time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC),
			Platform:    "CodeForces",
			ProblemKey:  "1A",
			ProblemName: "Theatre Square",
			ProblemURL:  "https://codeforces.com/problemset/problem/1/A",
			Verdict:     "AC",
		},
		{
			SubmittedAt: time.Date(2026, 12, 8, 2, 3, 4, 0, loc),
			Platform:    "AtCoder",
			ProblemKey:  "=1+1",
			ProblemName: "a,b\"c",
			ProblemURL:  "https://atcoder.jp/contests/abc",
			Verdict:     "WA",
		},
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, rows, loc); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	want := "\xef\xbb\xbf" +
		"提交时间,平台,题号,题名,题目链接,状态\n" +
		"2026-12-08 09:02:03,CodeForces,1A,Theatre Square,https://codeforces.com/problemset/problem/1/A,AC\n" +
		"2026-12-08 02:03:04,AtCoder,'=1+1,\"a,b\"\"c\",https://atcoder.jp/contests/abc,WA\n"
	if got := buf.String(); got != want {
		t.Fatalf("CSV golden mismatch\n got: %q\nwant: %q", got, want)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("missing UTF-8 BOM: % X", buf.Bytes()[:3])
	}
}

func TestWriteTXTGolden(t *testing.T) {
	loc := cst()
	rows := []Row{
		{
			SubmittedAt: time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC),
			Platform:    "CodeForces",
			ProblemKey:  "-1",
			ProblemName: "a\tb\nc",
			ProblemURL:  "https://example.com/x",
			Verdict:     "AC",
		},
		{
			SubmittedAt: time.Date(2026, 12, 8, 2, 3, 4, 0, loc),
			Platform:    "AtCoder",
			ProblemKey:  "P1001",
			ProblemName: "q\"x\ty",
			ProblemURL:  "",
			Verdict:     "WA",
		},
	}
	var buf bytes.Buffer
	if err := WriteTXT(&buf, rows, loc); err != nil {
		t.Fatalf("WriteTXT: %v", err)
	}
	want := "\xef\xbb\xbf" +
		"提交时间\t平台\t题号\t题名\t题目链接\t状态\n" +
		"2026-12-08 09:02:03\tCodeForces\t'-1\t\"a\tb\nc\"\thttps://example.com/x\tAC\n" +
		"2026-12-08 02:03:04\tAtCoder\tP1001\t\"q\"\"x\ty\"\t\tWA\n"
	if got := buf.String(); got != want {
		t.Fatalf("TXT golden mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestWriteEmptyRowsOnlyBOMAndHeader(t *testing.T) {
	loc := cst()
	cases := []struct {
		name string
		run  func(io.Writer, []Row, *time.Location) error
		want string
	}{
		{"csv", WriteCSV, "\xef\xbb\xbf提交时间,平台,题号,题名,题目链接,状态\n"},
		{"txt", WriteTXT, "\xef\xbb\xbf提交时间\t平台\t题号\t题名\t题目链接\t状态\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, rows := range [][]Row{nil, {}} {
				var buf bytes.Buffer
				if err := tc.run(&buf, rows, loc); err != nil {
					t.Fatalf("run: %v", err)
				}
				if got := buf.String(); got != tc.want {
					t.Fatalf("empty rows should be BOM+header\n got: %q\nwant: %q", got, tc.want)
				}
			}
		})
	}
}

func TestWriteCSVNilLocationUsesUTC(t *testing.T) {
	row := Row{SubmittedAt: time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC), Verdict: "AC"}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, []Row{row}, nil); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if !strings.Contains(buf.String(), "2026-12-08 01:02:03") {
		t.Fatalf("nil location should format in UTC, got %q", buf.String())
	}
}

func TestWriteCSVZeroTimeIsEmptyCell(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteCSV(&buf, []Row{{Verdict: "AC"}}, cst()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if !strings.Contains(buf.String(), "\n,,,,,AC\n") {
		t.Fatalf("zero time should produce an empty first cell, got %q", buf.String())
	}
}

func TestSanitizeCell(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"equals", "=1+1", "'=1+1"},
		{"plus", "+1", "'+1"},
		{"minus", "-1", "'-1"},
		{"at", "@x", "'@x"},
		{"space-equals", " =cmd", "' =cmd"},
		{"tab-at", "\t@x", "'\t@x"},
		{"cr-equals", "\r=1", "'\r=1"},
		{"lf-minus", "\n-sum", "'\n-sum"},
		{"mixed-leading", " \t\r\n=cmd", "' \t\r\n=cmd"},
		{"plain", "hello", "hello"},
		{"leading-space-plain", "  hello", "  hello"},
		{"empty", "", ""},
		{"all-whitespace", " \t\r\n", " \t\r\n"},
		{"chinese", "力扣第一题", "力扣第一题"},
		{"problem-key", "P1001", "P1001"},
		{"url", "https://example.com/?a=1", "https://example.com/?a=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeCell(tc.in); got != tc.want {
				t.Fatalf("SanitizeCell(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFilename(t *testing.T) {
	cases := []struct {
		name                           string
		studentNo10, studentNo7, name2 string
		username, ext, want            string
	}{
		{"student10-wins", "2023000001", "2300001", "张三", "zhangsan", "csv", "2023000001-张三.csv"},
		{"fallback-7", "", "2300001", "张三", "zhangsan", "csv", "2300001-张三.csv"},
		{"fallback-username", "", "", "张三", "zhangsan", "csv", "zhangsan-张三.csv"},
		{"fallback-user", "", "", "", "", "csv", "user.csv"},
		{"username-only", "", "", "", "zhangsan", "csv", "zhangsan.csv"},
		{"id-only", "2023000001", "", "", "", "csv", "2023000001.csv"},
		{"name-equals-id", "2023000001", "", "2023000001", "zs", "csv", "2023000001.csv"},
		{"invalid-chars", "2023000001", "", "A/B:C*D?E\"F<G>H|I\x01", "zs", "csv", "2023000001-ABCDEFGHI.csv"},
		{"extension-with-dot", "2023000001", "", "张三", "zs", ".txt", "2023000001-张三.txt"},
		{"no-extension", "2023000001", "", "张三", "zs", "", "2023000001-张三"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Filename(tc.studentNo10, tc.studentNo7, tc.name2, tc.username, tc.ext); got != tc.want {
				t.Fatalf("Filename() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFilenameTruncatesTo80Runes(t *testing.T) {
	got := Filename("2023000001", "", strings.Repeat("张", 200), "zs", "csv")
	if n := utf8.RuneCountInString(got); n != 80 {
		t.Fatalf("filename rune count = %d, want 80 (%q)", n, got)
	}
	if !strings.HasPrefix(got, "2023000001-张") || !strings.HasSuffix(got, ".csv") {
		t.Fatalf("unexpected truncated filename %q", got)
	}
}

func TestContentDisposition(t *testing.T) {
	got := ContentDisposition("2023000001-张三.csv")
	if !strings.HasPrefix(got, "attachment; filename=\"") {
		t.Fatalf("missing attachment header: %q", got)
	}
	if !strings.Contains(got, "filename=\"2023000001-__.csv\"") {
		t.Fatalf("ASCII fallback wrong: %q", got)
	}
	if !strings.Contains(got, "filename*=UTF-8''2023000001-%E5%BC%A0%E4%B8%89.csv") {
		t.Fatalf("RFC 5987 value wrong: %q", got)
	}
	fallback := got[strings.Index(got, "filename=\"")+len("filename=\""):]
	fallback = fallback[:strings.Index(fallback, "\"")]
	for _, r := range fallback {
		if r > 0x7e {
			t.Fatalf("ASCII fallback contains non-ASCII %q: %q", r, fallback)
		}
	}
}

func TestContentDispositionEscapesUnsafeASCII(t *testing.T) {
	got := ContentDisposition("a\"b\\c;d.csv")
	if !strings.Contains(got, "filename=\"a_b_c_d.csv\"") {
		t.Fatalf("ASCII fallback wrong: %q", got)
	}
	if !strings.Contains(got, "filename*=UTF-8''a%22b%5Cc%3Bd.csv") {
		t.Fatalf("percent encoding wrong: %q", got)
	}
}

func TestContentDispositionEmptyFallsBack(t *testing.T) {
	got := ContentDisposition("")
	if !strings.Contains(got, "filename=\"export\"") || !strings.Contains(got, "filename*=UTF-8''export") {
		t.Fatalf("empty filename should fall back to export: %q", got)
	}
}

func TestZipName(t *testing.T) {
	at := time.Date(2026, 12, 9, 23, 59, 0, 0, time.UTC)
	cases := []struct {
		scope string
		want  string
	}{
		{"计算机2301班", "计算机2301班-历史做题记录-20261209.zip"},
		{"A/B:C*?\"<>|队", "ABC队-历史做题记录-20261209.zip"},
		{"", "导出-历史做题记录-20261209.zip"},
	}
	for _, tc := range cases {
		if got := ZipName(tc.scope, at); got != tc.want {
			t.Fatalf("ZipName(%q) = %q, want %q", tc.scope, got, tc.want)
		}
	}
}

func TestWriteCSVLargeInput(t *testing.T) {
	const rowsN = 10000
	rows := make([]Row, rowsN)
	for i := range rows {
		rows[i] = Row{
			SubmittedAt: time.Unix(1700000000+int64(i), 0),
			Platform:    "CodeForces",
			ProblemKey:  "1A",
			ProblemName: "Theatre Square",
			ProblemURL:  "https://codeforces.com/problemset/problem/1/A",
			Verdict:     "AC",
		}
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, rows, cst()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if got := strings.Count(buf.String(), "\n"); got != rowsN+1 {
		t.Fatalf("line count = %d, want %d", got, rowsN+1)
	}
	if buf.Len() < rowsN*80 {
		t.Fatalf("suspiciously small CSV: %d bytes", buf.Len())
	}
}

func TestWriteCSVStreams200kRows(t *testing.T) {
	const rowsN = 200000
	rows := make([]Row, rowsN)
	for i := range rows {
		rows[i] = Row{
			SubmittedAt: time.Unix(1700000000+int64(i), 0),
			Platform:    "CodeForces",
			ProblemKey:  "1A",
			ProblemName: "Theatre Square",
			ProblemURL:  "https://codeforces.com/problemset/problem/1/A",
			Verdict:     "AC",
		}
	}
	if err := WriteCSV(io.Discard, rows, cst()); err != nil {
		t.Fatalf("WriteCSV 200k rows: %v", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestWriteCSVPropagatesWriterError(t *testing.T) {
	if err := WriteCSV(failingWriter{}, nil, cst()); err == nil {
		t.Fatal("expected writer error, got nil")
	}
}
