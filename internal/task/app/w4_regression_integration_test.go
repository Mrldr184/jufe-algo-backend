//go:build integration

package app_test

// W4 独立验证回归（真 PG）：P1-1 归档列表冻结 targets、P2-1 快照 username、
// P2-2 幂等 checked_by、P2-4 红点全量分页。
//
// 复用 w4_task_helpers_integration_test.go 的真库基座（testutil 一次性库 +
// 真 task 仓储 + 真 OJD JudgeSource + 内存 ORG/IAM 目录）。

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

// renameClass mutates the in-memory class name (simulates an admin rename).
func (d *fakeDirectory) renameClass(classID, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	brief, ok := d.classes[classID]
	if !ok {
		return
	}
	brief.Name = name
	d.classes[classID] = brief
}

func w4ManualInput(classID string, start, due time.Time) taskdomain.CreateInput {
	return w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "MANUAL", ManualTitle: "训练赛签到"},
	})
}

// TestW4RegressionArchivedListUsesFrozenTargets covers P1-1: an ARCHIVED list row
// must render targets from task_archives.snapshot, never from live ORG state.
func TestW4RegressionArchivedListUsesFrozenTargets(t *testing.T) {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	ctx := context.Background()
	adminID, aliceID := w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	stack.Org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	stack.Org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	stack.Org.addClass(classID, "计科2301", []string{aliceID})
	stack.Org.userClasses[aliceID] = taskapp.UserClasses{AdminClassID: classID}
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")

	start := now.Add(-7 * 24 * time.Hour)
	due := now.Add(-24 * time.Hour)
	created, err := stack.Service.Create(ctx, admin, w4ManualInput(classID, start, due))
	requireNoError(t, err, "create class task")
	if _, err := stack.Service.Archive(ctx, admin, created.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}

	// Rename the class and empty its roster: live resolution would now yield the
	// new name and zero members, so a frozen row proves the snapshot path.
	stack.Org.renameClass(classID, "改名后的班级")
	stack.Org.setClassMembers(classID, nil)

	page, err := stack.Service.List(ctx, admin, taskapp.ListQuery{Status: "ARCHIVED", Limit: 20})
	requireNoError(t, err, "list archived")
	if len(page.Rows) != 1 {
		t.Fatalf("archived rows = %d, want 1", len(page.Rows))
	}
	row := page.Rows[0].Task
	if row.Targets == nil || len(row.Targets) != 1 {
		t.Fatalf("archived row targets = %+v", row.Targets)
	}
	if row.Targets[0].Name != "计科2301" {
		t.Fatalf("archived list target name = %q, want frozen 计科2301 (live resolve leak)", row.Targets[0].Name)
	}

	detail, err := stack.Service.Get(ctx, admin, created.ID)
	requireNoError(t, err, "archived detail")
	if len(detail.Task.Targets) != 1 || detail.Task.Targets[0].Name != "计科2301" {
		t.Fatalf("archived detail targets = %+v", detail.Task.Targets)
	}
	if row.Targets[0].Name != detail.Task.Targets[0].Name {
		t.Fatalf("list target %q != detail target %q", row.Targets[0].Name, detail.Task.Targets[0].Name)
	}
	// The admin is not a member of the class target: my_completed must stay null.
	if row.MyCompleted != nil {
		t.Fatalf("archived row my_completed = %v, want nil for a non-member", *row.MyCompleted)
	}
}

// TestW4RegressionArchivedProgressHasUsername covers P2-1: snapshot members keep
// the username so the ARCHIVED progress matrix is not blank.
func TestW4RegressionArchivedProgressHasUsername(t *testing.T) {
	now := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	ctx := context.Background()
	adminID, aliceID := w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	stack.Org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	stack.Org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	stack.Org.addClass(classID, "计科2301", []string{aliceID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")

	created, err := stack.Service.Create(ctx, admin, w4ManualInput(classID, now.Add(-48*time.Hour), now.Add(-24*time.Hour)))
	requireNoError(t, err, "create")
	if _, err := stack.Service.Archive(ctx, admin, created.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}

	// Frozen JSON must carry username (《数据长什么样》 增补字段).
	raw, _, _ := stack.archiveRow(t, created.ID)
	var document struct {
		Members []struct {
			Username string `json:"username"`
		} `json:"members"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if len(document.Members) != 1 || document.Members[0].Username != "u_Alice" {
		t.Fatalf("snapshot members username = %+v, want u_Alice", document.Members)
	}

	progress, err := stack.Service.Progress(ctx, admin, created.ID)
	requireNoError(t, err, "archived progress")
	if !progress.FromSnapshot {
		t.Fatalf("archived progress from_snapshot = false")
	}
	member, ok := progressMember(progress, aliceID)
	if !ok {
		t.Fatalf("archived progress missing member %s", aliceID)
	}
	if member.Username != "u_Alice" {
		t.Fatalf("archived progress username = %q, want u_Alice", member.Username)
	}
}

// TestW4RegressionRepeatedCheckKeepsFirstCheckedBy covers P2-2: a second staff
// member re-confirming the same row returns the ORIGINAL checked_by.
func TestW4RegressionRepeatedCheckKeepsFirstCheckedBy(t *testing.T) {
	now := time.Date(2026, 4, 3, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	ctx := context.Background()
	adminID, teacherID, aliceID := w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	stack.Org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	stack.Org.addUser(teacherID, "教师", "TEACHER", "ACTIVE")
	stack.Org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	stack.Org.addClass(classID, "计科2301", []string{aliceID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	teacher := w4Actor(teacherID, authz.RoleTeacher, "教师")

	created, err := stack.Service.Create(ctx, admin, w4ManualInput(classID, now.Add(-48*time.Hour), now.Add(-24*time.Hour)))
	requireNoError(t, err, "create")
	detail, err := stack.Service.Get(ctx, admin, created.ID)
	requireNoError(t, err, "detail")
	var itemID string
	for _, item := range detail.Task.Items {
		if item.Type == taskdomain.ItemTypeManual {
			itemID = item.ID
		}
	}
	if itemID == "" {
		t.Fatal("manual item missing")
	}

	first, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: created.ID, ItemID: itemID, UserID: aliceID, Checked: true, Note: "A 确认",
	})
	requireNoError(t, err, "first check")
	if first.CheckedBy != adminID || !first.Checked {
		t.Fatalf("first check = %+v, want checked_by %s", first, adminID)
	}

	second, err := stack.Service.ManualCheck(ctx, teacher, taskapp.ManualCheckInput{
		TaskID: created.ID, ItemID: itemID, UserID: aliceID, Checked: true, Note: "B 确认",
	})
	requireNoError(t, err, "second check")
	if second.CheckedBy != adminID {
		t.Fatalf("second check checked_by = %s, want original %s", second.CheckedBy, adminID)
	}
	if second.Note == nil || *second.Note != "A 确认" {
		t.Fatalf("second check note = %v, want original A 确认", second.Note)
	}

	revoked, err := stack.Service.ManualCheck(ctx, teacher, taskapp.ManualCheckInput{
		TaskID: created.ID, ItemID: itemID, UserID: aliceID, Checked: false,
	})
	requireNoError(t, err, "revoke")
	if revoked.Checked || revoked.CheckedBy != teacherID {
		t.Fatalf("revoke result = %+v, want checked=false checked_by=%s", revoked, teacherID)
	}
}

// seedLightTask inserts one minimal ACTIVE task aimed at a single USER.
func (s *taskStack) seedLightTask(t *testing.T, creatorID, targetUserID, title string, createdAt time.Time) string {
	t.Helper()
	taskID := uuid.NewString()
	itemID := uuid.NewString()
	ctx := context.Background()
	if _, err := s.Pool.Exec(ctx, `
INSERT INTO task.tasks (id, title, description, creator_id, creator_role, start_at, due_at, status, created_at, updated_at)
VALUES ($1::uuid, $2, '', $3::uuid, 'ADMIN', $4, $5, 'ACTIVE', $6, $6)`,
		taskID, title, creatorID, createdAt.Add(-time.Hour), createdAt.Add(24*time.Hour), createdAt); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if _, err := s.Pool.Exec(ctx, `
INSERT INTO task.task_items (id, task_id, type, sort, manual_title) VALUES ($1::uuid, $2::uuid, 'MANUAL', 0, '签到')`,
		itemID, taskID); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	if _, err := s.Pool.Exec(ctx, `
INSERT INTO task.task_targets (id, task_id, target_type, target_id) VALUES (gen_random_uuid(), $1::uuid, 'USER', $2::uuid)`,
		taskID, targetUserID); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	return taskID
}

// TestW4RegressionBadgeCountsAllPages covers P2-4: 201 unfinished tasks must all
// be counted (no silent 200 cap), while self-created/ARCHIVED rows stay excluded.
func TestW4RegressionBadgeCountsAllPages(t *testing.T) {
	now := time.Date(2026, 4, 4, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	ctx := context.Background()
	adminID, aliceID := w4NewUserID(), w4NewUserID()
	stack.Org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	stack.Org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")

	const total = 201
	for i := 0; i < total; i++ {
		created := now.Add(-time.Duration(i+1) * time.Second)
		stack.seedLightTask(t, adminID, aliceID, "任务-"+strconv.Itoa(i), created)
	}

	// Self-created task assigned to self: excluded (R-W4-11).
	stack.seedLightTask(t, aliceID, aliceID, "自建任务", now)
	// ARCHIVED task assigned to alice: excluded by the ACTIVE filter.
	archivedID := stack.seedLightTask(t, adminID, aliceID, "已归档任务", now)
	if _, err := stack.Pool.Exec(ctx, `UPDATE task.tasks SET status = 'ARCHIVED', archived_at = now() WHERE id = $1::uuid`, archivedID); err != nil {
		t.Fatalf("archive seed task: %v", err)
	}

	count, err := stack.Service.BadgeCounts(ctx, alice)
	requireNoError(t, err, "badge counts")
	if count != total {
		t.Fatalf("badge count = %d, want %d (pagination must not cap)", count, total)
	}
}
