package domain

import (
	"testing"
	"time"
)

// TestSnapshotBaselineCutoff pins the 24h delta baseline: only a snapshot observed
// at or before now-24h counts as the comparison point.
func TestSnapshotBaselineCutoff(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	want := now.Add(-24 * time.Hour)
	if got := SnapshotBaselineCutoff(now); !got.Equal(want) {
		t.Fatalf("SnapshotBaselineCutoff = %s，want %s（最近一次 ≤24h 前快照）", got, want)
	}
	if SnapshotDeltaWindow != 24*time.Hour {
		t.Fatalf("SnapshotDeltaWindow = %s，want 24h", SnapshotDeltaWindow)
	}
}

// TestNormalizeVerdictAliases is the platform-wide verdict table (《数据长什么样》):
// English aliases, NowCoder Chinese substrings and LeetCode A_* enums must all
// normalize to the 9-value enum, and the known traps must not fall into AC.
func TestNormalizeVerdictAliases(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		// AC: exact aliases, Chinese substrings, check marks and full scores.
		{"ac acronym", "AC", "AC"},
		{"ac lowercase", "ac", "AC"},
		{"accepted padded", "  Accepted  ", "AC"},
		{"ok", "OK", "AC"},
		{"chinese correct", "答案正确", "AC"},
		{"chinese correct decorated", "答案正确（100 分）", "AC"},
		{"chinese passed", "通过", "AC"},
		{"check mark", "✓", "AC"},
		{"full score bare", "100", "AC"},
		{"full score chinese", "100 分", "AC"},
		{"full score chinese compact", "100分", "AC"},
		{"full score fraction", "100/100", "AC"},
		{"full score points", "100 PTS", "AC"},

		// WRONG_ANSWER: English aliases/prefix, Chinese substring, partial credit.
		{"wa acronym", "WA", "WRONG_ANSWER"},
		{"wa lowercase padded", " wa ", "WRONG_ANSWER"},
		{"wrong answer", "Wrong Answer", "WRONG_ANSWER"},
		{"wrong answer decorated", "Wrong Answer on test 3", "WRONG_ANSWER"},
		{"wrong enum", "WRONG_ANSWER", "WRONG_ANSWER"},
		{"wrong prefix only", "WRONG", "WRONG_ANSWER"},
		{"chinese wrong", "答案错误", "WRONG_ANSWER"},
		{"chinese wrong decorated", "答案错误（测试点 3）", "WRONG_ANSWER"},
		{"chinese wrong padded", "  答案错误  ", "WRONG_ANSWER"},
		{"partial correct", "部分正确", "WRONG_ANSWER"},
		{"partial english", "Partial Accepted", "WRONG_ANSWER"},

		// TIME_LIMIT_EXCEEDED.
		{"tle acronym", "TLE", "TIME_LIMIT_EXCEEDED"},
		{"time limit", "Time Limit Exceeded", "TIME_LIMIT_EXCEEDED"},
		{"time limit decorated", "Time Limit Exceeded on test 5", "TIME_LIMIT_EXCEEDED"},
		{"time limit enum", "TIME_LIMIT_EXCEEDED", "TIME_LIMIT_EXCEEDED"},
		{"chinese timeout", "运行超时", "TIME_LIMIT_EXCEEDED"},
		{"chinese timeout decorated", "运行超时（2000ms）", "TIME_LIMIT_EXCEEDED"},
		{"chinese timeout short", "超时", "TIME_LIMIT_EXCEEDED"},

		// MEMORY_LIMIT_EXCEEDED.
		{"mle acronym", "MLE", "MEMORY_LIMIT_EXCEEDED"},
		{"memory limit", "Memory Limit Exceeded", "MEMORY_LIMIT_EXCEEDED"},
		{"memory limit enum", "MEMORY_LIMIT_EXCEEDED", "MEMORY_LIMIT_EXCEEDED"},
		{"chinese memory limit", "内存超限", "MEMORY_LIMIT_EXCEEDED"},
		{"chinese memory limit decorated", "内存超限（256MB）", "MEMORY_LIMIT_EXCEEDED"},
		{"chinese memory over", "超内存", "MEMORY_LIMIT_EXCEEDED"},

		// RUNTIME_ERROR.
		{"re acronym", "RE", "RUNTIME_ERROR"},
		{"runtime error", "Runtime Error", "RUNTIME_ERROR"},
		{"runtime error enum", "RUNTIME_ERROR", "RUNTIME_ERROR"},
		{"chinese runtime error", "运行错误", "RUNTIME_ERROR"},
		{"chinese runtime error decorated", "运行错误（段错误）", "RUNTIME_ERROR"},
		{"chinese float error", "浮点错误", "RUNTIME_ERROR"},
		{"chinese segmentation fault", "段错误", "RUNTIME_ERROR"},
		{"chinese execution error", "执行出错", "RUNTIME_ERROR"},

		// COMPILE_ERROR.
		{"ce acronym", "CE", "COMPILE_ERROR"},
		{"compile error", "Compile Error", "COMPILE_ERROR"},
		{"compilation error", "Compilation Error", "COMPILE_ERROR"},
		{"chinese compile error", "编译错误", "COMPILE_ERROR"},
		{"chinese compile error decorated", "编译错误（第 3 行）", "COMPILE_ERROR"},

		// OUTPUT_LIMIT_EXCEEDED.
		{"ole acronym", "OLE", "OUTPUT_LIMIT_EXCEEDED"},
		{"output limit", "Output Limit Exceeded", "OUTPUT_LIMIT_EXCEEDED"},
		{"output limit enum", "OUTPUT_LIMIT_EXCEEDED", "OUTPUT_LIMIT_EXCEEDED"},
		{"chinese output limit", "输出超限", "OUTPUT_LIMIT_EXCEEDED"},
		{"chinese output limit decorated", "输出超限（10MB）", "OUTPUT_LIMIT_EXCEEDED"},

		// PRESENTATION_ERROR.
		{"pe acronym", "PE", "PRESENTATION_ERROR"},
		{"presentation error", "Presentation Error", "PRESENTATION_ERROR"},
		{"presentation error enum", "PRESENTATION_ERROR", "PRESENTATION_ERROR"},
		{"chinese presentation error", "格式错误", "PRESENTATION_ERROR"},
		{"chinese presentation error decorated", "格式错误（行尾空格）", "PRESENTATION_ERROR"},

		// LeetCode SubmissionStatus enum (《统计怎么算》 力扣 CN GraphQL).
		{"leetcode accepted", "A_10", "AC"},
		{"leetcode wrong", "A_11", "WRONG_ANSWER"},
		{"leetcode mle", "A_12", "MEMORY_LIMIT_EXCEEDED"},
		{"leetcode ole", "A_13", "OUTPUT_LIMIT_EXCEEDED"},
		{"leetcode tle", "A_14", "TIME_LIMIT_EXCEEDED"},
		{"leetcode re", "A_15", "RUNTIME_ERROR"},
		{"leetcode internal error", "A_16", "UNKNOWN"},
		{"leetcode compile", "A_20", "COMPILE_ERROR"},
		{"leetcode queue timeout", "A_30", "UNKNOWN"},
		{"leetcode lowercase padded", "  a_10 ", "AC"},
		{"leetcode lower internal error padded", " a_16 ", "UNKNOWN"},
		{"leetcode unknown error code", "A_21", "UNKNOWN"},

		// UNKNOWN: empty, still judging and genuinely unknown statuses.
		{"empty", "", "UNKNOWN"},
		{"blank", "   ", "UNKNOWN"},
		{"placeholder", "??", "UNKNOWN"},
		{"judging", "Judging", "UNKNOWN"},
		{"chinese judging", "判题中", "UNKNOWN"},
		{"compiling", "Compiling", "UNKNOWN"},
		{"compiling ellipsis", "Compiling...", "UNKNOWN"},
		{"voj network failure", "VOJ网络请求失败", "UNKNOWN"},
		{"partial score", "100/200", "UNKNOWN"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeVerdict(tc.raw); got != tc.want {
				t.Fatalf("NormalizeVerdict(%q) = %s, want %s", tc.raw, got, tc.want)
			}
		})
	}
}

// TestNormalizeVerdictOrderingTraps documents the two legacy ordering traps:
// partial credit/partial scores are never AC, and LeetCode platform errors are
// not judge outcomes (A_30 in particular is not TLE).
func TestNormalizeVerdictOrderingTraps(t *testing.T) {
	for _, raw := range []string{"部分正确", "PARTIAL", "100/200", "A_16", "A_30"} {
		if got := NormalizeVerdict(raw); got == "AC" {
			t.Fatalf("NormalizeVerdict(%q) = AC, trap must not be accepted", raw)
		}
	}
	if got := NormalizeVerdict("A_30"); got == "TIME_LIMIT_EXCEEDED" {
		t.Fatalf("NormalizeVerdict(A_30) = %s, platform queue timeout is not TLE", got)
	}
}

// TestNormalizeVerdictIdempotent guards double normalization at ingest: every
// already-normalized enum value must map to itself.
func TestNormalizeVerdictIdempotent(t *testing.T) {
	for _, verdict := range []string{
		"AC", "WRONG_ANSWER", "TIME_LIMIT_EXCEEDED", "MEMORY_LIMIT_EXCEEDED",
		"RUNTIME_ERROR", "COMPILE_ERROR", "OUTPUT_LIMIT_EXCEEDED",
		"PRESENTATION_ERROR", "UNKNOWN",
	} {
		if got := NormalizeVerdict(verdict); got != verdict {
			t.Fatalf("NormalizeVerdict(%q) = %s, want idempotent", verdict, got)
		}
	}
}

// TestPendingStatus covers 评测中判定（抓取管线据此决定「checkpoint 不许越过它」）.
//
// 两个方向都要钉死：把终态误判成 pending 会让断点永远推不动（每小时重抓同一批）；
// 反过来把 pending 当成终态更糟——以 UNKNOWN 落库后再也改不回来，统计永久错。
func TestPendingStatus(t *testing.T) {
	pending := []string{
		// CodeForces 评测中会省略 verdict 字段。
		"", "   ",
		"TESTING", " testing ", "IN_QUEUE", "IN QUEUE", "PENDING", "JUDGING", "Judging",
		"WAITING", "WJ", "QUEUE",
		// 牛客/洛谷页面上的中文状态。
		"正在评测", "评测中", "等待评测", "排队中", "判题中",
		// 牛客 VOJ 网络瞬态与编译阶段：未出终态，不得让 checkpoint 越过。
		"VOJ网络请求失败", "Compiling", "Compiling...", "COMPILING",
	}
	for _, raw := range pending {
		if !PendingStatus(raw) {
			t.Fatalf("PendingStatus(%q) = false, want true", raw)
		}
		// 不变式：评测中的状态归一到 UNKNOWN（立刻入库时显示为「结果未知」）。
		if got := NormalizeVerdict(raw); got != "UNKNOWN" {
			t.Fatalf("NormalizeVerdict(%q) = %s, want UNKNOWN（评测中不得落成终态）", raw, got)
		}
	}
	// 终态与「认不出的状态」都不算 pending：认不出的状态照旧落 UNKNOWN 并推进断点，
	// 否则平台换一个没见过的终态就会让同步永远卡在同一批。
	final := []string{
		"OK", "AC", "Accepted", "答案正确", "WRONG_ANSWER", "答案错误", "部分正确",
		"TLE", "运行超时", "COMPILE_ERROR", "编译错误", "A_10", "A_16", "A_30",
		"浮点错误", "段错误", "执行出错", "Compile Error", "Compilation Error",
		"100/200", "??", "HACKED",
	}
	// 牛客三类运行期中文终态统一归 RUNTIME_ERROR（非 pending）。
	for _, raw := range []string{"浮点错误", "段错误", "执行出错"} {
		if got := NormalizeVerdict(raw); got != "RUNTIME_ERROR" {
			t.Fatalf("NormalizeVerdict(%q) = %s, want RUNTIME_ERROR", raw, got)
		}
	}
	for _, raw := range final {
		if PendingStatus(raw) {
			t.Fatalf("PendingStatus(%q) = true, want false（终态/未知状态都不得卡住断点）", raw)
		}
	}
}

// TestIsACMatchesNormalizedVerdict keeps the ingest shortcut honest.
func TestIsACMatchesNormalizedVerdict(t *testing.T) {
	for _, raw := range []string{"AC", "Accepted", "答案正确", "✓", "100/100", "A_10"} {
		if !IsAC(raw) {
			t.Fatalf("IsAC(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{"", "WA", "部分正确", "100/200", "A_16", "A_30"} {
		if IsAC(raw) {
			t.Fatalf("IsAC(%q) = true, want false", raw)
		}
	}
}
