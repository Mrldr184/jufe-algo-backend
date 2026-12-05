package service

import (
	"jufe-algo/app/core_data/internal/data/model"
	"testing"
	"time"
)

func TestNormalizeVerdict(t *testing.T) {
	cases := map[string]string{
		"OK":       "AC",
		"AC":       "AC",
		"Accepted": "AC",
		"100":      "AC",
		"100 ✓":    "AC",
		"100/100":  "AC",
		"100 PTS":  "AC",
		"100 分":    "AC",
		"100分":     "AC",
		"答案正确":     "AC",
		// 100 前缀历史上被整体误判为 AC；"100/200" 只是部分分，绝不能算过题。
		"100/200":               "UNKNOWN",
		"100分/200分":             "UNKNOWN",
		"WA":                    "WA",
		"Wrong Answer":          "WA",
		"WRONG_ANSWER":          "WA",
		"部分正确":                  "WA",
		"PARTIAL":               "WA",
		"运行超时":                  "TLE",
		"Time Limit Exceeded":   "TLE",
		"TIME_LIMIT_EXCEEDED":   "TLE",
		"内存超限":                  "MLE",
		"Memory Limit Exceeded": "MLE",
		"MEMORY_LIMIT_EXCEEDED": "MLE",
		"运行错误":                  "RE",
		"Runtime Error":         "RE",
		"RUNTIME_ERROR":         "RE",
		"编译错误":                  "CE",
		"Compilation error":     "CE",
		"COMPILATION_ERROR":     "CE",
		"输出超限":                  "OLE",
		"OUTPUT_LIMIT_EXCEEDED": "OLE",
		"格式错误":                  "PE",
		"Presentation Error":    "PE",
		"Judging":               "UNKNOWN",
		"判题中":                   "UNKNOWN",
		"":                      "UNKNOWN",
	}
	for input, want := range cases {
		if got := NormalizeVerdict(input); got != want {
			t.Fatalf("NormalizeVerdict(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBuildProblemKey(t *testing.T) {
	cases := []struct {
		problem  string
		submitID string
		want     string
	}{
		{problem: " A+B ", submitID: "s1", want: "A+B"},
		{problem: "   ", submitID: " s1 ", want: "s1"},
		{problem: "", submitID: "s2", want: "s2"},
	}
	for _, tt := range cases {
		if got := BuildProblemKey(tt.problem, tt.submitID); got != tt.want {
			t.Fatalf("BuildProblemKey(%q,%q) = %q, want %q", tt.problem, tt.submitID, got, tt.want)
		}
	}
}

func TestNormalizeFetchedSubmitLogs(t *testing.T) {
	logs := []model.SubmitLog{
		{UserID: 9, Platform: "Wrong", SubmitID: " 1 ", ProblemName: " A ", RawStatus: " AC ", Time: time.Unix(100, 0)},
		{UserID: 9, Platform: "Wrong", SubmitID: "1", ProblemName: "A2", RawStatus: "OK", Time: time.Unix(101, 0)},
		{SubmitID: "", Time: time.Unix(102, 0)},
		{SubmitID: "2"},
		{SubmitID: "3", ProblemName: " ", Time: time.Unix(103, 0)},
	}

	normalized, skipped, err := normalizeFetchedSubmitLogs(7, "CodeForces", logs)
	if err != nil {
		t.Fatalf("normalizeFetchedSubmitLogs returned error: %v", err)
	}
	if skipped != 3 {
		t.Fatalf("skipped = %d, want 3", skipped)
	}
	if len(normalized) != 2 {
		t.Fatalf("len(normalized) = %d, want 2", len(normalized))
	}
	item := normalized[0]
	if item.UserID != 7 || item.Platform != "CodeForces" || item.SubmitID != "1" {
		t.Fatalf("normalized identity = (%d,%s,%s)", item.UserID, item.Platform, item.SubmitID)
	}
	if item.ProblemName != "A2" || item.RawStatus != "OK" || item.Verdict != "AC" || item.ProblemKey != "A2" {
		t.Fatalf("duplicate should keep latest row, got problem=%q raw=%q verdict=%q key=%q", item.ProblemName, item.RawStatus, item.Verdict, item.ProblemKey)
	}
	fallback := normalized[1]
	if fallback.ProblemKey != "3" {
		t.Fatalf("empty problem should fall back to submit id, got %q", fallback.ProblemKey)
	}
}

func TestNormalizeFetchedSubmitLogsRejectsAllInvalid(t *testing.T) {
	_, _, err := normalizeFetchedSubmitLogs(7, "CodeForces", []model.SubmitLog{
		{SubmitID: "", Time: time.Unix(100, 0)},
		{SubmitID: "2"},
	})
	if err == nil {
		t.Fatal("expected all-invalid result to be rejected")
	}
}

func TestRejectIncompleteFullFetch(t *testing.T) {
	if err := rejectIncompleteFullFetch("CodeForces", 999, 1000, true); err == nil {
		t.Fatal("expected incomplete full fetch to be rejected")
	}
	if err := rejectIncompleteFullFetch("CodeForces", 1000, 1000, true); err != nil {
		t.Fatalf("same-size full fetch should be accepted: %v", err)
	}
	if err := rejectIncompleteFullFetch("CodeForces", 100, 1000, false); err != nil {
		t.Fatalf("recent incremental fetch should be accepted: %v", err)
	}
	if err := rejectIncompleteFullFetch("CodeForces", 0, 0, true); err != nil {
		t.Fatalf("first full fetch should be accepted: %v", err)
	}
}

func TestNormalizeFetchedSubmitLogsPreservesExplicitProblemKey(t *testing.T) {
	logs := []model.SubmitLog{
		{
			SubmitID:    "lc-prob-777",
			ProblemName: "two-sum 1. 两数之和",
			ProblemKey:  "two-sum",
			RawStatus:   "AC",
			Time:        time.Unix(1764000000, 0),
		},
	}
	normalized, skipped, err := normalizeFetchedSubmitLogs(5, "LeetCode", logs)
	if err != nil || skipped != 0 || len(normalized) != 1 {
		t.Fatalf("got (%+v,%d,%v)", normalized, skipped, err)
	}
	if normalized[0].ProblemKey != "two-sum" || normalized[0].Verdict != "AC" {
		t.Fatalf("explicit ProblemKey should be preserved, got %+v", normalized[0])
	}
}
