package service

import (
	"jufe-algo/app/core_data/internal/data/model"
	"strings"
	"testing"
	"time"
)

func TestCalculateContestProblemMatrix(t *testing.T) {
	start := time.Date(2026, 6, 28, 20, 0, 0, 0, time.UTC)
	end := start.Add(100 * time.Minute)
	problems := []contestProblemMeta{
		{Key: "abc001_a", Index: "A", Name: "A"},
		{Key: "abc001_b", Index: "B", Name: "B"},
		{Key: "abc001_c", Index: "C", Name: "C"},
	}
	submissions := []model.SubmitLog{
		{UserID: 1, ProblemName: "abc001_a", Verdict: "WA", Time: start.Add(4 * time.Minute)},
		{UserID: 1, ProblemName: "abc001_a", Verdict: "AC", Time: start.Add(10 * time.Minute)},
		{UserID: 1, ProblemName: "abc001_b", Verdict: "WA", Time: start.Add(20 * time.Minute)},
		{UserID: 1, ProblemName: "abc001_b", Verdict: "WA", Time: start.Add(21 * time.Minute)},
		{UserID: 1, ProblemName: "abc001_b", Verdict: "AC", Time: end.Add(5 * time.Minute)},
		{UserID: 2, ProblemName: "abc001_a", Verdict: "AC", Time: start.Add(8 * time.Minute)},
		{UserID: 2, ProblemName: "abc001_c", Verdict: "WA", Time: start.Add(30 * time.Minute)},
	}

	got := calculateContestProblemMatrix(start, end, true, problems, submissions, []int64{1, 2}, []int64{1, 2})
	if got.penaltyByUser[1] != 30 {
		t.Fatalf("user 1 penalty = %d, want 30", got.penaltyByUser[1])
	}
	if got.penaltyByUser[2] != 8 {
		t.Fatalf("user 2 penalty = %d, want 8", got.penaltyByUser[2])
	}
	aStat := got.problemStats["abc001_a"]
	if aStat.contestAccepted != 2 || aStat.contestAttempted != 2 {
		t.Fatalf("A stat = %+v, want accepted=2 attempted=2", aStat)
	}
	bStat := got.problemStats["abc001_b"]
	if bStat.contestAccepted != 0 || bStat.contestAttempted != 1 || bStat.upsolveAccepted != 1 {
		t.Fatalf("B stat = %+v, want accepted=0 attempted=1 upsolve=1", bStat)
	}
	userOne := got.resultsByUser[1]
	if userOne[0].Status != "contest_ac" || userOne[0].AcceptedMinute != 10 || userOne[0].WrongBeforeAc != 1 {
		t.Fatalf("user 1 A result = %+v", userOne[0])
	}
	if userOne[1].Status != "upsolve_ac" || !userOne[1].Upsolved || userOne[1].WrongAttempts != 2 {
		t.Fatalf("user 1 B result = %+v", userOne[1])
	}
	userTwo := got.resultsByUser[2]
	if userTwo[2].Status != "contest_failed" || userTwo[2].WrongAttempts != 1 {
		t.Fatalf("user 2 C result = %+v", userTwo[2])
	}
}

func TestContestPlatformMatchingIgnoresCase(t *testing.T) {
	if !isContestPlatform("Codeforces", "CodeForces") {
		t.Fatal("Codeforces platform names should match case-insensitively")
	}
	if got := deriveProblemIndex("Codeforces", "2226", "2226-C Mental Monumental (Easy Version)", 0); got != "C" {
		t.Fatalf("deriveProblemIndex with legacy Codeforces casing = %q, want C", got)
	}
}

func TestProblemAliasesMatchSubmissionTitles(t *testing.T) {
	start := time.Date(2026, 6, 28, 20, 0, 0, 0, time.UTC)
	problems := []contestProblemMeta{
		{
			Key:     "A",
			Index:   "A",
			Name:    "签到题",
			Aliases: []string{"签到题"},
		},
	}
	submissions := []model.SubmitLog{
		{UserID: 1, ProblemName: "签到题", Verdict: "AC", Time: start.Add(3 * time.Minute)},
	}

	got := calculateContestProblemMatrix(start, start.Add(time.Hour), true, problems, submissions, []int64{1}, []int64{1})
	user := got.resultsByUser[1]
	if len(user) != 1 || user[0].Status != "contest_ac" || user[0].AcceptedMinute != 3 {
		t.Fatalf("alias result = %+v, want contest_ac at minute 3", user)
	}
}

func TestSynthesizeNowCoderProblemsKeepsTotalCount(t *testing.T) {
	problems := synthesizeNowCoderProblems("12345", 3, []model.SubmitLog{
		{ProblemName: "A 题目一"},
	})
	if len(problems) != 3 {
		t.Fatalf("len(problems) = %d, want 3", len(problems))
	}
	if problems[0].Key != "A 题目一" || problems[0].URL == "" {
		t.Fatalf("first problem = %+v, want submitted problem with URL", problems[0])
	}
	if problems[2].Index != "C" || problems[2].URL == "" {
		t.Fatalf("third problem = %+v, want synthesized C with URL", problems[2])
	}
}

func TestUnixOrZeroTreatsYearOneSentinelAsZero(t *testing.T) {
	shanghai := time.FixedZone("CST", 8*3600)
	sentinel := time.Date(1, 1, 1, 0, 0, 0, 0, shanghai)
	if sentinel.IsZero() {
		t.Fatal("fixture should be a non-zero instant in a non-UTC location")
	}
	if got := unixOrZero(sentinel); got != 0 {
		t.Fatalf("unixOrZero(year-one sentinel) = %d, want 0", got)
	}
	if got := unixOrZeroPtr(&sentinel); got != 0 {
		t.Fatalf("unixOrZeroPtr(year-one sentinel) = %d, want 0", got)
	}
	if got := unixOrZero(time.Time{}); got != 0 {
		t.Fatalf("unixOrZero(zero time) = %d, want 0", got)
	}
	realTime := time.Date(2026, 6, 28, 20, 0, 0, 0, time.UTC)
	if got := unixOrZero(realTime); got != realTime.Unix() {
		t.Fatalf("unixOrZero(real time) = %d, want %d", got, realTime.Unix())
	}
}

// TestLegacyContestWindowWhereRequiresEmptyContest 锁定时间窗回退条件：
// 必须带 contest_id = ”，否则窗口内其它比赛的提交会被混进本场矩阵。
func TestLegacyContestWindowWhereRequiresEmptyContest(t *testing.T) {
	start := time.Date(2026, 6, 28, 20, 0, 0, 0, time.UTC)
	end := start.Add(100 * time.Minute)
	where, args := legacyContestWindowWhere("NowCoder", []int64{1, 2}, start, end)

	if !strings.Contains(where, "contest_id = ''") {
		t.Fatalf("回退条件缺少 contest_id = '': %q", where)
	}
	if strings.Contains(where, "contest_id <> ") || strings.Contains(where, "contest_id = ?") {
		t.Fatalf("回退条件不应按具体比赛过滤: %q", where)
	}
	if len(args) != 4 {
		t.Fatalf("args 数量 = %d, want 4: %#v", len(args), args)
	}
	if args[0] != "NowCoder" {
		t.Fatalf("args[0] = %#v, want NowCoder", args[0])
	}
	if ids, ok := args[1].([]int64); !ok || len(ids) != 2 {
		t.Fatalf("args[1] = %#v, want []int64{1,2}", args[1])
	}
	if args[2] != start || args[3] != end {
		t.Fatalf("时间窗参数 = %#v %#v, want %v %v", args[2], args[3], start, end)
	}
}
