//go:build integration

package app_test

// 独立验证（t5）· 任务硬删除的数据库后果（L3，真 PG16 + 真仓储）。
//
// 期望来源：01b §1~§3（四张子表全部 ON DELETE CASCADE、checks 经复合 FK 传递、
// archives 随任务删除、零阻塞）、§6（权限矩阵：创建者/ADMIN；助教/教师仅本人）、
// §7.3（204 场景 / 404 重复删 / 422 标题不符 / 403 越权）、08 §2.11。
//
// 断言的是「删完之后库里还剩什么」，不锁 SQL 文本与 repo 调用次数。

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

// countTaskRows counts the rows of one task-owned table (table names are fixed
// literals here, never interpolated input).
func (s *taskStack) countTaskRows(t *testing.T, table, taskID string) int {
	t.Helper()
	queries := map[string]string{
		"task.task_items":    "SELECT count(*) FROM task.task_items WHERE task_id = $1::uuid",
		"task.task_targets":  "SELECT count(*) FROM task.task_targets WHERE task_id = $1::uuid",
		"task.task_checks":   "SELECT count(*) FROM task.task_checks WHERE task_id = $1::uuid",
		"task.task_archives": "SELECT count(*) FROM task.task_archives WHERE task_id = $1::uuid",
	}
	query, ok := queries[table]
	if !ok {
		t.Fatalf("countTaskRows: unexpected table %q", table)
	}
	var count int
	if err := s.Pool.QueryRow(context.Background(), query, taskID).Scan(&count); err != nil {
		t.Fatalf("count %s for %s: %v", table, taskID, err)
	}
	return count
}

// manualItemID returns the single MANUAL item of one task view.
func manualItemID(t *testing.T, view taskapp.TaskView) string {
	t.Helper()
	for _, item := range view.Items {
		if item.Type == taskdomain.ItemTypeManual {
			return item.ID
		}
	}
	t.Fatalf("task %s has no MANUAL item", view.ID)
	return ""
}

// qaTaskStack seeds one admin and two students in one class.
func qaTaskStack(t *testing.T) (*taskStack, string, string, string, string) {
	t.Helper()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	adminID, aliceID, bobID := w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addUser(bobID, "Bob", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2601", []string{aliceID, bobID})
	return stack, adminID, aliceID, bobID, classID
}

// TestQATaskDeleteCascadesChildren covers 01b §1/§2：一条 DELETE 连带 items →
// checks（复合 FK 传递）、targets；同一库里的其他任务不受影响。
func TestQATaskDeleteCascadesChildren(t *testing.T) {
	stack, adminID, aliceID, _, classID := qaTaskStack(t)
	ctx := context.Background()
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	view, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "100-a", ProblemName: "A"},
		{Type: "COUNT", TargetCount: w4CountPtr(2)},
		{Type: "MANUAL", ManualTitle: "训练赛"},
	}))
	requireNoError(t, err, "create task")
	taskID := view.ID
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID(t, view), UserID: aliceID, Checked: true, Note: "到场",
	}); err != nil {
		t.Fatalf("manual check: %v", err)
	}

	// 另一条任务：删除必须只影响目标任务。
	other, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "MANUAL", ManualTitle: "另一条任务"},
	}))
	requireNoError(t, err, "create other task")

	if items := stack.countTaskRows(t, "task.task_items", taskID); items != 3 {
		t.Fatalf("items before delete = %d, want 3", items)
	}
	for _, table := range []string{"task.task_targets", "task.task_checks"} {
		if count := stack.countTaskRows(t, table, taskID); count != 1 {
			t.Fatalf("%s before delete = %d, want 1", table, count)
		}
	}

	digest, err := stack.Service.Delete(ctx, admin, taskID, view.Title)
	requireNoError(t, err, "delete task")

	// 审计摘要：删除前算好（硬删后只剩它），计数与题项类型必须真实。
	if digest.Title != view.Title || digest.Status != taskdomain.StatusActive {
		t.Fatalf("digest title/status = %q/%q", digest.Title, digest.Status)
	}
	if digest.Counts.Items != 3 || digest.Counts.Targets != 1 || digest.Counts.Checks != 1 {
		t.Fatalf("digest counts = %+v, want items=3 targets=1 checks=1", digest.Counts)
	}
	if digest.ItemTypes["PROBLEM"] != 1 || digest.ItemTypes["COUNT"] != 1 || digest.ItemTypes["MANUAL"] != 1 {
		t.Fatalf("digest itemTypes = %+v", digest.ItemTypes)
	}
	if len(digest.Items) != 3 || len(digest.Targets) != 1 {
		t.Fatalf("digest items/targets = %d/%d, want 3/1", len(digest.Items), len(digest.Targets))
	}
	if digest.Targets[0].Type != "CLASS" || digest.Targets[0].ID != classID || digest.Targets[0].Name != "计科2601" {
		t.Fatalf("digest target = %+v, want CLASS/%s/计科2601", digest.Targets[0], classID)
	}

	// 级联：四张子表该 task 行数全 0（checks 只能经复合 FK 传递删除，必须显式断言）。
	for _, table := range []string{"task.task_items", "task.task_targets", "task.task_checks", "task.task_archives"} {
		if count := stack.countTaskRows(t, table, taskID); count != 0 {
			t.Fatalf("%s after delete = %d, want 0", table, count)
		}
	}
	if _, err := stack.Service.Get(ctx, admin, taskID); err == nil {
		t.Fatal("deleted task is still readable")
	} else {
		requireProblem(t, err, problem.NotFound, 404)
	}
	// 重复删除：404 NOT_FOUND（硬删除无残留行，不做 204 幂等）。
	if _, err := stack.Service.Delete(ctx, admin, taskID, view.Title); err == nil {
		t.Fatal("repeat delete accepted")
	} else {
		requireProblem(t, err, problem.NotFound, 404)
	}

	// 隔离性：另一条任务与它的人工确认不受影响。
	if items := stack.countTaskRows(t, "task.task_items", other.ID); items != 1 {
		t.Fatalf("other task items = %d, want 1", items)
	}
	if targets := stack.countTaskRows(t, "task.task_targets", other.ID); targets != 1 {
		t.Fatalf("other task targets = %d, want 1", targets)
	}
	if _, err := stack.Service.Get(ctx, admin, other.ID); err != nil {
		t.Fatalf("other task must stay readable: %v", err)
	}
}

// TestQATaskDeleteArchivedTaskRemovesSnapshot covers 01b §3：archives 一起删，
// 冻结统计只能进审计摘要；ARCHIVED 也可删（01b §6）。
func TestQATaskDeleteArchivedTaskRemovesSnapshot(t *testing.T) {
	stack, adminID, aliceID, _, classID := qaTaskStack(t)
	ctx := context.Background()
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	view, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "MANUAL", ManualTitle: "签到"},
	}))
	requireNoError(t, err, "create task")
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: view.ID, ItemID: manualItemID(t, view), UserID: aliceID, Checked: true,
	}); err != nil {
		t.Fatalf("manual check: %v", err)
	}
	if _, err := stack.Service.Archive(ctx, admin, view.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if rows := stack.archiveRowCount(t, view.ID); rows != 1 {
		t.Fatalf("archive rows = %d, want 1", rows)
	}

	digest, err := stack.Service.Delete(ctx, admin, view.ID, view.Title)
	requireNoError(t, err, "delete archived task")
	if digest.Status != taskdomain.StatusArchived || digest.ArchivedAt == nil {
		t.Fatalf("digest status/archivedAt = %q/%v, want ARCHIVED with a timestamp", digest.Status, digest.ArchivedAt)
	}
	if digest.ArchiveTotals == nil {
		t.Fatal("digest must copy the frozen totals of an ARCHIVED task (the snapshot disappears)")
	}
	if digest.ArchiveTotals.Total <= 0 || digest.ArchiveTotals.Done < 0 {
		t.Fatalf("digest archiveTotals = %+v", digest.ArchiveTotals)
	}
	for _, table := range []string{"task.task_items", "task.task_checks", "task.task_archives"} {
		if count := stack.countTaskRows(t, table, view.ID); count != 0 {
			t.Fatalf("%s after deleting an ARCHIVED task = %d, want 0", table, count)
		}
	}
}

// TestQATaskDeleteTitleAndPermission covers 01b §6/§7.3.
func TestQATaskDeleteTitleAndPermission(t *testing.T) {
	stack, adminID, aliceID, bobID, classID := qaTaskStack(t)
	ctx := context.Background()
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")
	bob := w4Actor(bobID, authz.RoleStudent, "Bob")
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	view, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "MANUAL", ManualTitle: "签到"},
	}))
	requireNoError(t, err, "create task")

	// 标题不符 → 422，且任务不动（先鉴权后比标题都不允许半删）。
	if _, err := stack.Service.Delete(ctx, admin, view.ID, view.Title+"x"); err == nil {
		t.Fatal("mismatched confirm_title accepted")
	} else {
		requireProblem(t, err, problem.Unprocessable, 422)
	}
	// 非创建者（同班学生）→ 403 PERMISSION_DENIED，任务仍在。
	if _, err := stack.Service.Delete(ctx, bob, view.ID, view.Title); err == nil {
		t.Fatal("non-owner delete accepted")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}
	if _, err := stack.Service.Get(ctx, admin, view.ID); err != nil {
		t.Fatalf("task must survive a rejected delete: %v", err)
	}
	// 未知任务 → 404（不是 403：先锁行再鉴权，201 §7.3 的 404 语义）。
	if _, err := stack.Service.Delete(ctx, admin, uuid.NewString(), "x"); err == nil {
		t.Fatal("unknown task delete accepted")
	} else {
		requireProblem(t, err, problem.NotFound, 404)
	}

	// 创建者本人（学生）可以删自己的个人任务；标题两端空白按去空白后比对。
	// 题项必须避开 MANUAL：学生不能建手动项（08 §2.11 的 staff-only 门槛），
	// 而 MANUAL/COUNT/PROBLEM 对「创建者可删」这条断言没有区别。
	personal, err := stack.Service.Create(ctx, alice, w4UserInput(aliceID, start, due, []taskdomain.ItemInput{
		{Type: "COUNT", TargetCount: w4CountPtr(3)},
	}))
	requireNoError(t, err, "create personal task")
	if _, err := stack.Service.Delete(ctx, alice, personal.ID, "  "+personal.Title+"  "); err != nil {
		t.Fatalf("creator must be able to delete with padded confirm_title: %v", err)
	}
	if _, err := stack.Service.Get(ctx, alice, personal.ID); err == nil {
		t.Fatal("personal task still readable after delete")
	}

	// 并发/已消失：行被别处删掉后再调 Delete → Lock 无行 → 404。
	gone, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "MANUAL", ManualTitle: "已被外部删除"},
	}))
	requireNoError(t, err, "create vanish target")
	if _, err := stack.Pool.Exec(ctx, "DELETE FROM task.tasks WHERE id = $1::uuid", gone.ID); err != nil {
		t.Fatalf("delete row directly: %v", err)
	}
	if _, err := stack.Service.Delete(ctx, admin, gone.ID, gone.Title); err == nil {
		t.Fatal("delete after the row vanished accepted")
	} else {
		requireProblem(t, err, problem.NotFound, 404)
	}
}
