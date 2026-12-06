package service

// Phase 2 题目解析/判定对齐单测（无 DB：ProblemDal 用 fake 注入）。

import (
	"context"
	"testing"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/problem"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// fakeProblemLookup 是 problemLegacyLookup 的测试替身。
type fakeProblemLookup struct {
	rows map[string][]dal.LegacyRow
	err  error
}

func (f *fakeProblemLookup) LookupLegacyKeys(_ context.Context, platform string, _ []string, _ int64) ([]dal.LegacyRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[platform], nil
}

func resolveCtx(userID int64) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: userID, RoleID: 3})
}

func TestCanonicalProblemPairsNormalization(t *testing.T) {
	items := []model.TaskItem{
		{ID: 1, ItemType: model.TaskItemTypeProblem, Platform: "CodeForces", ProblemKey: "1A"},
		{ID: 2, ItemType: model.TaskItemTypeProblem, Platform: "CodeForces", ProblemKey: "1-A"},
		{ID: 3, ItemType: model.TaskItemTypeProblem, Platform: "AtCoder", ProblemKey: "ABC372_C"},
		{ID: 4, ItemType: model.TaskItemTypeManual, ManualTitle: "手动"},
		{ID: 5, ItemType: model.TaskItemTypeCount, TargetCount: intPtrTest(3)},
	}
	pairs := canonicalProblemPairs(items)
	if len(pairs) != 2 {
		t.Fatalf("canonical pairs = %v, want 2（1A/1-A 归一后去重）", pairs)
	}
	seen := map[[2]string]bool{}
	for _, pair := range pairs {
		seen[pair] = true
	}
	if !seen[[2]string{"CodeForces", "1-A"}] || !seen[[2]string{"AtCoder", "abc372_c"}] {
		t.Fatalf("canonical pairs 内容错误: %v", pairs)
	}
}

func TestExpandedPairsFromRows(t *testing.T) {
	pairs := [][2]string{{"CodeForces", "1-A"}, {"AtCoder", "abc372_c"}}
	rows := map[string][]dal.LegacyRow{
		"CodeForces": {
			{LegacyKey: "1-A Game", ProblemName: "1-A Game", Solvers: 3},
			{LegacyKey: "2-B Other", ProblemName: "2-B Other", Solvers: 9}, // 不属于任何 canonical，应忽略
		},
		"AtCoder": {
			{LegacyKey: "abc372_c", ProblemName: "abc372_c", Solvers: 1},
		},
	}
	expanded := expandedPairsFromRows(pairs, rows)
	want := map[[2]string]bool{
		{"CodeForces", "1-A"}:      true,
		{"CodeForces", "1-A Game"}: true,
		{"AtCoder", "abc372_c"}:    true,
	}
	if len(expanded) != len(want) {
		t.Fatalf("expanded = %v, want %d 项", expanded, len(want))
	}
	for _, pair := range expanded {
		if !want[pair] {
			t.Fatalf("expanded 出现非预期 pair: %v（全部 %v）", pair, expanded)
		}
	}
}

func TestCanonicalSolvedSet(t *testing.T) {
	raw := map[dal.SolvedPair]struct{}{
		{UserID: 7, Platform: "CodeForces", ProblemKey: "1-A Game"}: {},
		{UserID: 7, Platform: "AtCoder", ProblemKey: "abc372_c"}:    {},
	}
	canonical := canonicalSolvedSet(raw)
	if _, ok := canonical[dal.SolvedPair{UserID: 7, Platform: "CodeForces", ProblemKey: "1-A"}]; !ok {
		t.Fatalf("旧版 key 未回填 canonical: %v", canonical)
	}
	if _, ok := canonical[dal.SolvedPair{UserID: 7, Platform: "AtCoder", ProblemKey: "abc372_c"}]; !ok {
		t.Fatalf("canonical key 丢失: %v", canonical)
	}
}

func TestLegacyDisplayName(t *testing.T) {
	if got := legacyDisplayName("CodeForces", []dal.LegacyRow{{LegacyKey: "1-A Game"}}); got != "Game" {
		t.Fatalf("CF 题名 = %q, want Game", got)
	}
	if got := legacyDisplayName("NowCoder", []dal.LegacyRow{{LegacyKey: "21301 牛客练习赛"}}); got != "牛客练习赛" {
		t.Fatalf("牛客题名 = %q, want 牛客练习赛", got)
	}
	if got := legacyDisplayName("LuoGu", []dal.LegacyRow{{LegacyKey: "P1001", ProblemName: "采药"}}); got != "采药" {
		t.Fatalf("洛谷题名 = %q, want 采药", got)
	}
	if got := legacyDisplayName("AtCoder", []dal.LegacyRow{{LegacyKey: "abc372_c", ProblemName: "abc372_c"}}); got != "" {
		t.Fatalf("AtCoder 无独立题名时应为空，实际 %q", got)
	}
}

func TestExpandedProblemPairsWithFake(t *testing.T) {
	service := &TaskService{problemDal: &fakeProblemLookup{rows: map[string][]dal.LegacyRow{
		"CodeForces": {{LegacyKey: "1-A Game", ProblemName: "1-A Game", Solvers: 2}},
	}}}
	items := []model.TaskItem{{ID: 1, ItemType: model.TaskItemTypeProblem, Platform: "CodeForces", ProblemKey: "1A"}}
	expanded, err := service.expandedProblemPairs(context.Background(), items)
	if err != nil {
		t.Fatalf("展开失败: %v", err)
	}
	got := map[[2]string]bool{}
	for _, pair := range expanded {
		got[pair] = true
	}
	if !got[[2]string{"CodeForces", "1-A"}] || !got[[2]string{"CodeForces", "1-A Game"}] {
		t.Fatalf("expanded pairs = %v, want canonical + legacy", expanded)
	}
	// 无 problemDal 时退化为 canonical。
	bare := &TaskService{}
	expanded, err = bare.expandedProblemPairs(context.Background(), items)
	if err != nil || len(expanded) != 1 || expanded[0] != [2]string{"CodeForces", "1-A"} {
		t.Fatalf("裸装配展开 = %v err=%v, want canonical only", expanded, err)
	}
}

func TestResolveProblem(t *testing.T) {
	lookup := &fakeProblemLookup{rows: map[string][]dal.LegacyRow{
		"CodeForces": {{LegacyKey: "1679-A Game of the Rows", ProblemName: "1679-A Game of the Rows", Solvers: 5, MySolved: true}},
		"LuoGu":      {{LegacyKey: "P1001", ProblemName: "采药", Solvers: 8}},
	}}
	service := &TaskService{problemDal: lookup}
	req := &ResolveProblemRequest{Lines: []string{
		"https://codeforces.com/problemset/problem/1679/A",
		"1000",
		"https://leetcode.cn/problems/two-sum/",
		"洛谷 P1001",
	}}
	reply, err := service.ResolveProblem(resolveCtx(11), req)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	data := reply.Data
	if data.Resolved != 2 || data.Failed != 2 || len(data.Items) != 4 {
		t.Fatalf("resolved/failed = %d/%d items=%d, want 2/2/4: %+v", data.Resolved, data.Failed, len(data.Items), data.Items)
	}
	cf := data.Items[0]
	if !cf.OK || cf.Platform != problem.CodeForces || cf.ProblemKey != "1679-A" ||
		!cf.Known || !cf.MySolved || cf.Solvers != 5 || cf.ProblemName != "Game of the Rows" || cf.Source != "db" {
		t.Fatalf("CF 行解析错误: %+v", cf)
	}
	if data.Items[1].ErrorCode != problem.CodeAmbiguous {
		t.Fatalf("纯数字行错误码 = %q, want %q", data.Items[1].ErrorCode, problem.CodeAmbiguous)
	}
	if data.Items[2].OK || data.Items[2].ErrorCode != "PLATFORM_UNSUPPORTED" || data.Items[2].Platform != problem.LeetCode {
		t.Fatalf("力扣行应拒绝作为指定题: %+v", data.Items[2])
	}
	luogu := data.Items[3]
	if !luogu.OK || luogu.ProblemKey != "P1001" || luogu.ProblemName != "采药" || luogu.Solvers != 8 {
		t.Fatalf("洛谷行解析错误: %+v", luogu)
	}
}

func TestResolveProblemValidationAndRateLimit(t *testing.T) {
	service := &TaskService{}
	// 未登录 401。
	if _, err := service.ResolveProblem(context.Background(), &ResolveProblemRequest{Lines: []string{"P1001"}}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 err=%v, want 401", err)
	}
	// 空行 400。
	if _, err := service.ResolveProblem(resolveCtx(12), &ResolveProblemRequest{}); kerrors.Code(err) != 400 {
		t.Fatalf("空 lines err=%v, want 400", err)
	}
	// 超过 20 行 400。
	lines := make([]string, 21)
	for i := range lines {
		lines[i] = "P1001"
	}
	if _, err := service.ResolveProblem(resolveCtx(13), &ResolveProblemRequest{Lines: lines}); kerrors.Code(err) != 400 {
		t.Fatalf("21 行 err=%v, want 400", err)
	}
	// 每用户 10 次/分钟：第 11 次 429。
	ctx := resolveCtx(987654)
	for i := 0; i < 10; i++ {
		if _, err := service.ResolveProblem(ctx, &ResolveProblemRequest{Lines: []string{"P1001"}}); err != nil {
			t.Fatalf("第 %d 次解析应成功: %v", i+1, err)
		}
	}
	if _, err := service.ResolveProblem(ctx, &ResolveProblemRequest{Lines: []string{"P1001"}}); kerrors.Code(err) != 429 {
		t.Fatalf("第 11 次 err=%v, want 429", err)
	}
}

// intPtrTest 构造 *int（count item 用）。
func intPtrTest(v int) *int { return &v }
