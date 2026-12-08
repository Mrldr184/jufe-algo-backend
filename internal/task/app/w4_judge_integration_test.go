//go:build integration

package app_test

// W4 独立测试（C1）· A 判定矩阵（真 PG + 真 OJD JudgeSource，06 W4-04 / 08 §2.11-2/3/9）。
//
// 本文件锁「上层聚合 + 生产 SQL 端口」的接缝：
//   · PROBLEM 生涯 AC（布置前也算）/ 不同平台同 key 不算；
//   · COUNT 窗口 [start_at,due_at) 半开、窗口外不计、同题多 AC 去重、
//     LEETCODE 排除、过期后新 AC 不计；
//   · MANUAL 人工确认即完成、撤销回自动、人工优先、非成员确认被拒；
//   · 成员按当前班级实时解析。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-A01~A11/A13/A14。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

func w4CountPtr(v int) *int { return &v }

// myProgressOf loads the caller's own progress view (detail projection).
func myProgressOf(t *testing.T, stack *taskStack, actor taskapp.Actor, taskID string) *taskapp.UserProgress {
	t.Helper()
	detail, err := stack.Service.Get(context.Background(), actor, taskID)
	requireNoError(t, err, "detail for progress")
	if detail.MyProgress == nil {
		t.Fatalf("caller %s is not a member of task %s", actor.ID, taskID)
	}
	return detail.MyProgress
}

// TestW4JudgeMatrixIntegration covers T-A01/A02/A13/A14 on a live task.
func TestW4JudgeMatrixIntegration(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	adminID, aliceID, bobID, carolID, daveID := w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addUser(bobID, "Bob", "STUDENT", "ACTIVE")
	org.addUser(carolID, "Carol", "STUDENT", "ACTIVE")
	org.addUser(daveID, "Dave", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2301", []string{aliceID, bobID, carolID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")
	bob := w4Actor(bobID, authz.RoleStudent, "Bob")
	dave := w4Actor(daveID, authz.RoleStudent, "Dave")

	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	input := w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "100-a", ProblemName: "A"},
	})
	view, err := stack.Service.Create(ctx, admin, input)
	requireNoError(t, err, "create matrix task")
	taskID := view.ID

	// T-A01: career AC earned long before the task start still counts.
	stack.seedSolved(t, aliceID, "CODEFORCES", "100-A", start.Add(-30*24*time.Hour))
	// bob has no CF solved fact at all.
	// carol solved the SAME key on a different platform: must not satisfy CF (T-A02).
	stack.seedSolved(t, carolID, "ATCODER", "100-A", start.Add(-24*time.Hour))

	aliceMy := myProgressOf(t, stack, alice, taskID)
	if !aliceMy.Completed || len(aliceMy.Items) != 1 || !aliceMy.Items[0].Done || aliceMy.Items[0].Source != taskdomain.SourceAuto {
		t.Fatalf("alice must complete the pre-assignment AC item: %+v", aliceMy)
	}
	bobMy := myProgressOf(t, stack, bob, taskID)
	if bobMy.Completed || bobMy.Items[0].Done {
		t.Fatalf("bob has no CF AC: %+v", bobMy)
	}
	// carol is a member (progress allowed) but the CF item stays open.
	carolProgress, err := stack.Service.Progress(ctx, w4Actor(carolID, authz.RoleStudent, "Carol"), taskID)
	requireNoError(t, err, "carol progress")
	carolRow, ok := progressMember(carolProgress, carolID)
	if !ok || carolRow.Completed || carolRow.Items[0].Done {
		t.Fatalf("carol solved the key on another platform; CF item must stay open: %+v", carolRow)
	}

	// T-A13: members resolve from the CURRENT class membership on every read.
	stats, err := stack.Service.Statistics(ctx, admin, taskID)
	requireNoError(t, err, "statistics")
	if stats.TotalMembers != 3 || stats.CompletedMembers != 1 {
		t.Fatalf("statistics = total:%d completed:%d, want 3/1", stats.TotalMembers, stats.CompletedMembers)
	}
	if !floatClose(stats.CompletionRate, 33.3) {
		t.Fatalf("completion rate = %v, want 33.3", stats.CompletionRate)
	}
	org.setClassMembers(classID, []string{aliceID, bobID})
	stats, err = stack.Service.Statistics(ctx, admin, taskID)
	requireNoError(t, err, "statistics after class change")
	if stats.TotalMembers != 2 || stats.CompletedMembers != 1 {
		t.Fatalf("live member resolution after class change: total=%d completed=%d, want 2/1", stats.TotalMembers, stats.CompletedMembers)
	}

	// T-A14: a non-member cannot read the progress matrix; students who are not
	// the creator cannot read statistics either.
	if _, err := stack.Service.Progress(ctx, dave, taskID); err == nil {
		t.Fatal("non-member progress must be forbidden")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}
	if _, err := stack.Service.Statistics(ctx, alice, taskID); err == nil {
		t.Fatal("student statistics must be forbidden (08 §0.1 task.stats_export)")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}
}

// TestW4JudgeCountWindowIntegration covers T-A04/A05/A06/A07.
func TestW4JudgeCountWindowIntegration(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC) // after due_at
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	adminID, aliceID, bobID, carolID := w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addUser(bobID, "Bob", "STUDENT", "ACTIVE")
	org.addUser(carolID, "Carol", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2302", []string{aliceID, bobID, carolID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")
	bob := w4Actor(bobID, authz.RoleStudent, "Bob")

	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	input := w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "COUNT", TargetCount: w4CountPtr(3)},
	})
	view, err := stack.Service.Create(ctx, admin, input)
	requireNoError(t, err, "create count task")
	taskID := view.ID

	// alice: k1 at start (inclusive), duplicate k1, k2 at due-1s (inclusive),
	// k3 at due (excluded), k4 before start (excluded), LEETCODE lc1 in window (excluded),
	// ATCODER k5 in window (counts: COUNT is platform-agnostic).
	stack.seedSubmission(t, aliceID, "CODEFORCES", "a1", "k1", "AC", start)
	stack.seedSubmission(t, aliceID, "CODEFORCES", "a2", "k1", "AC", start.Add(time.Minute))
	stack.seedSubmission(t, aliceID, "CODEFORCES", "a3", "k2", "AC", due.Add(-time.Second))
	stack.seedSubmission(t, aliceID, "CODEFORCES", "a4", "k3", "AC", due)
	stack.seedSubmission(t, aliceID, "CODEFORCES", "a5", "k4", "AC", start.Add(-time.Second))
	stack.seedSubmission(t, aliceID, "ATCODER", "a6", "k5", "AC", start.Add(time.Hour))
	stack.seedSubmission(t, aliceID, "LEETCODE", "a7", "two-sum", "AC", start.Add(2*time.Hour))
	// carol reaches exactly 3 distinct in-window ACs.
	stack.seedSubmission(t, carolID, "CODEFORCES", "c1", "k1", "AC", start)
	stack.seedSubmission(t, carolID, "CODEFORCES", "c2", "k2", "AC", start.Add(time.Hour))
	stack.seedSubmission(t, carolID, "CODEFORCES", "c3", "k3", "AC", due.Add(-time.Second))
	// bob only has excluded rows: exactly due, before start, LEETCODE, after due, WA.
	stack.seedSubmission(t, bobID, "CODEFORCES", "b1", "x1", "AC", due)
	stack.seedSubmission(t, bobID, "CODEFORCES", "b2", "x2", "AC", start.Add(-time.Hour))
	stack.seedSubmission(t, bobID, "LEETCODE", "b3", "two-sum", "AC", start.Add(time.Hour))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b4", "x4", "AC", due.Add(time.Hour))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b5", "x5", "WRONG_ANSWER", start.Add(time.Hour))

	itemDone := func() int {
		stats, statErr := stack.Service.Statistics(ctx, admin, taskID)
		requireNoError(t, statErr, "statistics")
		if len(stats.Items) != 1 {
			t.Fatalf("items = %d", len(stats.Items))
		}
		return stats.Items[0].Done
	}

	// T-A04/A05/A06: alice (k1,k2,k5 = 3) + carol (k1,k2,k3 = 3) done; bob 0.
	if done := itemDone(); done != 2 {
		t.Fatalf("count item done = %d, want 2 (alice/carol); bob's excluded rows must not count", done)
	}
	aliceMatrix, err := stack.Service.Progress(ctx, alice, taskID)
	requireNoError(t, err, "alice progress")
	aliceRow, ok := progressMember(aliceMatrix, aliceID)
	if !ok || !aliceRow.Completed || !aliceRow.Items[0].Done {
		t.Fatalf("alice reached target: %+v", aliceRow)
	}
	if aliceMatrix.FromSnapshot {
		t.Fatal("ACTIVE task progress must not come from a snapshot")
	}
	bobMatrix, err := stack.Service.Progress(ctx, bob, taskID)
	requireNoError(t, err, "bob progress")
	bobRow, _ := progressMember(bobMatrix, bobID)
	if bobRow.Completed || bobRow.Items[0].Done {
		t.Fatalf("bob below target (window/dedupe/LEETCODE/expiry rules): %+v", bobRow)
	}

	// T-A07: ACs submitted at/after due_at (and a fresh judgment after expiry)
	// never change the fixed [start_at,due_at) count.
	stack.seedSubmission(t, bobID, "CODEFORCES", "b6", "y1", "AC", due.Add(time.Minute))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b7", "y2", "AC", due.Add(2*time.Minute))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b8", "y3", "AC", due.Add(3*time.Minute))
	if done := itemDone(); done != 2 {
		t.Fatalf("post-due ACs changed the window count: done=%d, want 2", done)
	}

	// Live positive path: in-window ACs count, the same (platform,key) twice counts
	// once, and the member completes exactly at the threshold.
	stack.seedSubmission(t, bobID, "CODEFORCES", "b9", "k1", "AC", start)
	stack.seedSubmission(t, bobID, "CODEFORCES", "b10", "k1", "AC", start.Add(time.Minute))
	bobMatrix, err = stack.Service.Progress(ctx, bob, taskID)
	requireNoError(t, err, "bob progress after one key")
	bobRow, _ = progressMember(bobMatrix, bobID)
	if bobRow.Completed || bobRow.Items[0].Done {
		t.Fatalf("bob count = 1 < 3: %+v", bobRow)
	}
	stack.seedSubmission(t, bobID, "CODEFORCES", "b11", "k2", "AC", start.Add(2*time.Minute))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b12", "k3", "AC", due.Add(-time.Second))
	bobMatrix, err = stack.Service.Progress(ctx, bob, taskID)
	requireNoError(t, err, "bob progress at target")
	bobRow, _ = progressMember(bobMatrix, bobID)
	if !bobRow.Completed {
		t.Fatalf("bob reached 3 distinct in-window ACs: %+v", bobRow)
	}
	if done := itemDone(); done != 3 {
		t.Fatalf("count item done = %d, want 3", done)
	}
}

// TestW4ManualCheckIntegration covers T-A08/A09/A11.
func TestW4ManualCheckIntegration(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	adminID, aliceID, bobID, daveID := w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addUser(bobID, "Bob", "STUDENT", "ACTIVE")
	org.addUser(daveID, "Dave", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2303", []string{aliceID, bobID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")
	bob := w4Actor(bobID, authz.RoleStudent, "Bob")

	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	input := w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "300-a", ProblemName: "A"},
		{Type: "MANUAL", ManualTitle: "参加训练赛"},
	})
	view, err := stack.Service.Create(ctx, admin, input)
	requireNoError(t, err, "create manual task")
	taskID := view.ID
	stack.seedSolved(t, aliceID, "CODEFORCES", "300-A", start.Add(-time.Hour))
	stack.seedSolved(t, bobID, "CODEFORCES", "300-A", start.Add(-time.Hour))

	detail, err := stack.Service.Get(ctx, admin, taskID)
	requireNoError(t, err, "detail")
	var problemItemID, manualItemID string
	for _, item := range detail.Task.Items {
		switch item.Type {
		case taskdomain.ItemTypeProblem:
			problemItemID = item.ID
		case taskdomain.ItemTypeManual:
			manualItemID = item.ID
		}
	}
	if problemItemID == "" || manualItemID == "" {
		t.Fatalf("items not resolved: %+v", detail.Task.Items)
	}

	// T-A08: no checks means MANUAL stays open.
	aliceMy := myProgressOf(t, stack, alice, taskID)
	if aliceMy.Completed || aliceMy.DoneItems != 1 {
		t.Fatalf("manual item must stay open before confirmation: %+v", aliceMy)
	}

	// Confirm -> completed with MANUAL source; repeated confirmation is idempotent.
	for repeat := 0; repeat < 2; repeat++ {
		result, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
			TaskID: taskID, ItemID: manualItemID, UserID: aliceID, Checked: true, Note: "到场",
		})
		requireNoError(t, err, "manual check")
		if !result.Checked || result.CheckedBy != adminID {
			t.Fatalf("manual check result = %+v", result)
		}
	}
	if count := stack.manualCheckCount(t, taskID); count != 1 {
		t.Fatalf("idempotent confirmation wrote %d rows, want 1", count)
	}
	aliceMy = myProgressOf(t, stack, alice, taskID)
	if !aliceMy.Completed || aliceMy.DoneItems != 2 {
		t.Fatalf("manual confirmation must complete the task: %+v", aliceMy)
	}
	if sourceOfUserProgress(aliceMy, manualItemID) != taskdomain.SourceManual {
		t.Fatalf("manual item source = %q, want MANUAL", sourceOfUserProgress(aliceMy, manualItemID))
	}

	// Revoke -> manual item falls back to automatic (no auto fact -> open again).
	result, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID, UserID: aliceID, Checked: false,
	})
	requireNoError(t, err, "revoke manual check")
	if result.Checked {
		t.Fatalf("revoked check result = %+v", result)
	}
	aliceMy = myProgressOf(t, stack, alice, taskID)
	if aliceMy.Completed || aliceMy.DoneItems != 1 {
		t.Fatalf("revoked manual check must fall back to auto: %+v", aliceMy)
	}

	// The app layer only accepts MANUAL items for new checks (legacy rows may still
	// override auto; that is covered by the direct-seed case below).
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: problemItemID, UserID: bobID, Checked: true,
	}); err == nil {
		t.Fatal("confirming a PROBLEM item through the API must be rejected")
	} else {
		requireProblem(t, err, problem.Unprocessable, 422)
	}

	// T-A09 (domain semantics on stored rows): a task_checks row overrides an
	// auto-completed PROBLEM -> MANUAL; deleting it falls back to AUTO.
	stack.seedCheck(t, taskID, problemItemID, bobID, adminID, "legacy override")
	bobMy := myProgressOf(t, stack, bob, taskID)
	if source := sourceOfUserProgress(bobMy, problemItemID); source != taskdomain.SourceManual {
		t.Fatalf("stored override source = %q, want MANUAL", source)
	}
	stack.deleteCheck(t, taskID, problemItemID, bobID)
	bobMy = myProgressOf(t, stack, bob, taskID)
	if source := sourceOfUserProgress(bobMy, problemItemID); source != taskdomain.SourceAuto {
		t.Fatalf("override revoke source = %q, want AUTO", source)
	}
	if !bobMy.Items[0].Done {
		t.Fatal("auto AC must keep the PROBLEM item done after revoking the override")
	}

	// T-A11: a staff member cannot confirm a non-member; a student cannot confirm
	// anyone at all.
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID, UserID: daveID, Checked: true,
	}); err == nil {
		t.Fatal("confirming a non-member must fail")
	} else {
		requireProblem(t, err, problem.NotFound, 404)
	}
	if _, err := stack.Service.ManualCheck(ctx, alice, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID, UserID: bobID, Checked: true,
	}); err == nil {
		t.Fatal("student manual check must be forbidden")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}
}

func sourceOfUserProgress(progress *taskapp.UserProgress, itemID string) string {
	if progress == nil {
		return ""
	}
	for _, item := range progress.Items {
		if item.ItemID == itemID {
			return item.Source
		}
	}
	return ""
}
