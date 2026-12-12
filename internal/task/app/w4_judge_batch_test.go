package app_test

// W4 独立测试（C1）· A 判定批量形态与 422 语义（06 W4-04 / 08 §2.11-2）。
//
// 这里用「计数 fake」锁死 Judge 的批量形状：一次判定 = 去重平台数 + 1 次
// OJD 调用（有 COUNT 项时），绝不允许退化成 O(items) 或 O(members)。
// 同时验证「力扣不能做 PROBLEM」在 domain 校验层就是 422 UNPROCESSABLE。
//

import (
	"context"
	"net/http"
	"testing"
	"time"

	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

// fakeCheckRepo is an in-memory CheckRepo for the pure Judge tests.
type fakeCheckRepo struct{ checks []taskdomain.Check }

func (f *fakeCheckRepo) Insert(context.Context, taskdomain.Check) (bool, error) {
	return false, nil
}
func (f *fakeCheckRepo) Delete(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (f *fakeCheckRepo) ListByTask(context.Context, string) ([]taskdomain.Check, error) {
	return f.checks, nil
}
func (f *fakeCheckRepo) ListByTaskUsers(context.Context, string, []string) ([]taskdomain.Check, error) {
	return f.checks, nil
}

// DeleteByUser satisfies the TASK deletion Purger slice (task_checks cleanup).
func (f *fakeCheckRepo) DeleteByUser(context.Context, string) (int64, error) {
	return 0, nil
}

// CountByTask satisfies the delete-digest slice (hard delete, 08 §2.11).
func (f *fakeCheckRepo) CountByTask(context.Context, string) (int64, error) {
	return int64(len(f.checks)), nil
}

// solvedCall records one SolvedKeys invocation.
type solvedCall struct {
	userIDs  []string
	platform string
	keys     []string
}

// countingJudgeSource counts OJD port calls; it returns fixed facts.
type countingJudgeSource struct {
	solvedCalls []solvedCall
	countCalls  int
	countFrom   string
	countTo     string
}

func (s *countingJudgeSource) SolvedKeys(_ context.Context, userIDs []string, platform string, keys []string) (map[string]map[string]bool, error) {
	s.solvedCalls = append(s.solvedCalls, solvedCall{userIDs: userIDs, platform: platform, keys: keys})
	return map[string]map[string]bool{}, nil
}

func (s *countingJudgeSource) CountDistinctACInWindow(_ context.Context, _ []string, from, to time.Time) (map[string]int, error) {
	s.countCalls++
	s.countFrom = from.Format(time.RFC3339Nano)
	s.countTo = to.Format(time.RFC3339Nano)
	return map[string]int{}, nil
}

func w4ProblemItem(id, platform, key string) taskdomain.Item {
	return taskdomain.Item{ID: id, Type: taskdomain.ItemTypeProblem, Platform: platform, ProblemKey: key}
}

func w4CountItem(id string, target int) taskdomain.Item {
	return taskdomain.Item{ID: id, Type: taskdomain.ItemTypeCount, TargetCount: target}
}

func w4ManualItem(id string) taskdomain.Item {
	return taskdomain.Item{ID: id, Type: taskdomain.ItemTypeManual, ManualTitle: "训练赛"}
}

// TestW4JudgeBatchCallShape is T-A12: OJD calls == distinct platforms + 1.
func TestW4JudgeBatchCallShape(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	due := start.Add(7 * 24 * time.Hour)
	items := []taskdomain.Item{
		// Two keys on CodeForces must share ONE call.
		w4ProblemItem("p1", "CODEFORCES", "1679-B"),
		w4ProblemItem("p2", "CODEFORCES", "1679-C"),
		w4ProblemItem("p3", "ATCODER", "abc-100"),
		w4ProblemItem("p4", "NOWCODER", "12345"),
		w4CountItem("c1", 3),
		w4ManualItem("m1"),
	}
	task := taskdomain.Task{ID: "t1", StartAt: start, DueAt: due, Items: items}
	members := []taskdomain.Member{{UserID: "u1"}, {UserID: "u2"}}

	source := &countingJudgeSource{}
	judge := taskapp.NewJudge(&fakeCheckRepo{}, source)
	if _, err := judge.Judge(context.Background(), task, members); err != nil {
		t.Fatalf("Judge: %v", err)
	}

	if len(source.solvedCalls) != 3 {
		t.Fatalf("SolvedKeys calls = %d, want 3 (one per distinct platform)", len(source.solvedCalls))
	}
	if source.countCalls != 1 {
		t.Fatalf("CountDistinctACInWindow calls = %d, want 1", source.countCalls)
	}
	byPlatform := make(map[string]solvedCall, len(source.solvedCalls))
	for _, call := range source.solvedCalls {
		if _, dup := byPlatform[call.platform]; dup {
			t.Fatalf("platform %s queried twice; keys must be batched per platform", call.platform)
		}
		byPlatform[call.platform] = call
		if len(call.userIDs) != len(members) {
			t.Fatalf("platform %s userIDs = %v, want all %d members", call.platform, call.userIDs, len(members))
		}
	}
	if got := byPlatform["CODEFORCES"].keys; len(got) != 2 {
		t.Fatalf("CodeForces keys = %v, want both deduped keys", got)
	}
	for _, key := range []string{"1679-B", "1679-C"} {
		found := false
		for _, got := range byPlatform["CODEFORCES"].keys {
			if got == key {
				found = true
			}
		}
		if !found {
			t.Fatalf("CodeForces batch missing %s: %v", key, byPlatform["CODEFORCES"].keys)
		}
	}
	if source.countFrom != start.Format(time.RFC3339Nano) || source.countTo != due.Format(time.RFC3339Nano) {
		t.Fatalf("COUNT window = [%s,%s), want [%s,%s)", source.countFrom, source.countTo, start, due)
	}
}

// TestW4JudgeBatchNoCountHasNoWindowCall covers the count-free shape.
func TestW4JudgeBatchNoCountHasNoWindowCall(t *testing.T) {
	task := taskdomain.Task{ID: "t1", Items: []taskdomain.Item{w4ProblemItem("p1", "CODEFORCES", "1-A")}}
	source := &countingJudgeSource{}
	judge := taskapp.NewJudge(&fakeCheckRepo{}, source)
	if _, err := judge.Judge(context.Background(), task, []taskdomain.Member{{UserID: "u1"}}); err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if len(source.solvedCalls) != 1 || source.countCalls != 0 {
		t.Fatalf("calls = solved:%d count:%d, want solved:1 count:0", len(source.solvedCalls), source.countCalls)
	}
}

// TestW4JudgeBatchSamePlatformDedupesItems keeps 20 CodeForces items at 1 call:
// the batch shape must not degrade to O(items).
func TestW4JudgeBatchSamePlatformDedupesItems(t *testing.T) {
	items := make([]taskdomain.Item, 0, 20)
	for i := 0; i < 20; i++ {
		items = append(items, w4ProblemItem("p"+string(rune('a'+i)), "CODEFORCES", "k"+string(rune('a'+i))))
	}
	// Add a duplicate problem key; the port must receive it once.
	items = append(items, w4ProblemItem("dup", "CODEFORCES", "ka"))
	task := taskdomain.Task{ID: "t1", Items: items}
	source := &countingJudgeSource{}
	judge := taskapp.NewJudge(&fakeCheckRepo{}, source)
	if _, err := judge.Judge(context.Background(), task, []taskdomain.Member{{UserID: "u1"}}); err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if len(source.solvedCalls) != 1 {
		t.Fatalf("SolvedKeys calls = %d, want 1", len(source.solvedCalls))
	}
	if got := len(source.solvedCalls[0].keys); got != 20 {
		t.Fatalf("keys = %d, want 20 (duplicate key deduped)", got)
	}
}

// TestW4JudgeBatchEmptyInputsHaveNoCalls covers the empty short-circuits.
func TestW4JudgeBatchEmptyInputsHaveNoCalls(t *testing.T) {
	cases := []struct {
		name    string
		task    taskdomain.Task
		members []taskdomain.Member
	}{
		{"no members", taskdomain.Task{ID: "t1", Items: []taskdomain.Item{w4ProblemItem("p1", "CODEFORCES", "1-A")}}, nil},
		{"no items", taskdomain.Task{ID: "t1"}, []taskdomain.Member{{UserID: "u1"}}},
		{"neither", taskdomain.Task{ID: "t1"}, nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source := &countingJudgeSource{}
			judge := taskapp.NewJudge(&fakeCheckRepo{}, source)
			if _, err := judge.Judge(context.Background(), testCase.task, testCase.members); err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if len(source.solvedCalls) != 0 || source.countCalls != 0 {
				t.Fatalf("calls = solved:%d count:%d, want 0", len(source.solvedCalls), source.countCalls)
			}
		})
	}
}

// TestW4LeetCodeProblemRejected422 is T-A03: LeetCode cannot be a PROBLEM item;
// the domain error maps to 422 UNPROCESSABLE at the app boundary.
func TestW4LeetCodeProblemRejected422(t *testing.T) {
	target := taskdomain.TargetInput{Type: "USER", ID: "6f1f9c2e-0000-4000-8000-000000000001"}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	input := taskdomain.CreateInput{
		Title:   "力扣指定题",
		StartAt: start,
		DueAt:   start.Add(24 * time.Hour),
		Items: []taskdomain.ItemInput{
			{Type: "PROBLEM", Platform: "LeetCode", ProblemKey: "two-sum"},
		},
		Targets: []taskdomain.TargetInput{target},
	}
	_, err := taskdomain.Validate(input)
	if err == nil {
		t.Fatal("LeetCode PROBLEM must be rejected")
	}
	if code, ok := taskdomain.CodeOf(err); !ok || code != taskdomain.CodeUnprocessable {
		t.Fatalf("domain code = %q (ok=%v), want UNPROCESSABLE: %v", code, ok, err)
	}
	appErr := taskapp.AsProblem(err)
	asProblem := problem.AsError(appErr)
	if asProblem == nil {
		t.Fatalf("AsProblem did not return a problem error: %v", appErr)
	}
	if asProblem.Status != http.StatusUnprocessableEntity || asProblem.Code != problem.Unprocessable {
		t.Fatalf("problem = %d/%s, want 422/UNPROCESSABLE", asProblem.Status, asProblem.Code)
	}

	// LeetCode is still allowed for COUNT (no platform field) and MANUAL items.
	countTarget := 10
	allowed := taskdomain.CreateInput{
		Title: "力扣只能用刷题量/手动", StartAt: start, DueAt: start.Add(24 * time.Hour),
		Items: []taskdomain.ItemInput{
			{Type: "COUNT", TargetCount: &countTarget},
			{Type: "MANUAL", ManualTitle: "力扣打卡"},
		},
		Targets: []taskdomain.TargetInput{target},
	}
	if _, err := taskdomain.Validate(allowed); err != nil {
		t.Fatalf("COUNT/MANUAL with LeetCode context must be allowed: %v", err)
	}
}

// TestW4TaskItemsLimitLiteralPinned pins the items ceiling with literals:
// 50 items are accepted, 51 are rejected as 422 UNPROCESSABLE. The expectations
// deliberately do not read domain.MaxItems, so mutating the constant (M6a) cannot
// turn this case green; the constant itself is also asserted literally.
func TestW4TaskItemsLimitLiteralPinned(t *testing.T) {
	const literalLimit = 50
	if taskdomain.MaxItems != literalLimit {
		t.Fatalf("domain.MaxItems = %d, want literal %d (08 §2.11-7)", taskdomain.MaxItems, literalLimit)
	}
	one := 1
	build := func(count int) taskdomain.CreateInput {
		items := make([]taskdomain.ItemInput, 0, count)
		for i := 0; i < count; i++ {
			items = append(items, taskdomain.ItemInput{Type: "COUNT", TargetCount: &one})
		}
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		return taskdomain.CreateInput{
			Title: "W4 items 上限", StartAt: start, DueAt: start.Add(24 * time.Hour),
			Items:   items,
			Targets: []taskdomain.TargetInput{{Type: "USER", ID: "6f1f9c2e-0000-4000-8000-000000000001"}},
		}
	}
	// Exactly 50 is allowed.
	if _, err := taskdomain.Validate(build(literalLimit)); err != nil {
		t.Fatalf("50 items must be accepted: %v", err)
	}
	// 51 is rejected and maps to 422 UNPROCESSABLE at the app boundary.
	_, err := taskdomain.Validate(build(literalLimit + 1))
	if err == nil {
		t.Fatalf("%d items must be rejected", literalLimit+1)
	}
	if code, ok := taskdomain.CodeOf(err); !ok || code != taskdomain.CodeUnprocessable {
		t.Fatalf("domain code = %q (ok=%v), want UNPROCESSABLE: %v", code, ok, err)
	}
	asProblem := problem.AsError(taskapp.AsProblem(err))
	if asProblem == nil || asProblem.Status != http.StatusUnprocessableEntity || asProblem.Code != problem.Unprocessable {
		t.Fatalf("problem mapping = %v, want 422/UNPROCESSABLE", asProblem)
	}
}
