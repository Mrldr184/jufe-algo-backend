//go:build integration

package app_test

// W4 独立测试（C1）· B 归档/快照/只读/PATCH（06 W4-05 / 08 §2.11-4、§6-3；07 §3.7、§4-6）。
//
// 覆盖：快照结构齐全、仅 ACTIVE→ARCHIVED、重复归档 409、归档后
// statistics/progress/target-summary/Get 只读快照（新增 AC/转班/退队不改数字）、
// 归档后 manual-check 409、PATCH=旧任务归档+新任务新建。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-B01~B04/B06/B07。

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
)

// TestW4ArchiveSnapshotStructure covers T-B01/B02/B07.
func TestW4ArchiveSnapshotStructure(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	adminID, aliceID, bobID := w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	org.addUser(adminID, "管理员", "ADMIN", "ACTIVE")
	org.addUser(aliceID, "Alice", "STUDENT", "ACTIVE")
	org.addUser(bobID, "Bob", "STUDENT", "ACTIVE")
	org.addClass(classID, "计科2301", []string{aliceID, bobID})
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

	stack.seedSolved(t, aliceID, "CODEFORCES", "100-A", start.Add(-time.Hour))
	stack.seedSubmission(t, aliceID, "CODEFORCES", "s1", "k1", "AC", start)
	stack.seedSubmission(t, aliceID, "CODEFORCES", "s2", "k2", "AC", start.Add(time.Hour))

	detail, err := stack.Service.Get(ctx, admin, taskID)
	requireNoError(t, err, "detail before archive")
	var manualItemID string
	for _, item := range detail.Task.Items {
		if item.Type == taskdomain.ItemTypeManual {
			manualItemID = item.ID
		}
	}
	if manualItemID == "" {
		t.Fatal("manual item missing")
	}
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID, UserID: aliceID, Checked: true, Note: "确认到场",
	}); err != nil {
		t.Fatalf("manual check before archive: %v", err)
	}

	archived, err := stack.Service.Archive(ctx, admin, taskID)
	requireNoError(t, err, "archive")
	if archived.ID != taskID || archived.Status != taskdomain.StatusArchived {
		t.Fatalf("archive result = %+v, want id=%s status=ARCHIVED", archived, taskID)
	}
	if archived.ArchivedAt == nil || !archived.ArchivedAt.UTC().Equal(now) {
		t.Fatalf("archive result archived_at = %v, want %s", archived.ArchivedAt, now)
	}
	if status := stack.taskStatus(t, taskID); status != taskdomain.StatusArchived {
		t.Fatalf("task status = %q, want ARCHIVED", status)
	}

	raw, archivedBy, archivedAt := stack.archiveRow(t, taskID)
	if archivedBy != adminID {
		t.Fatalf("archived_by = %s, want %s", archivedBy, adminID)
	}
	if !archivedAt.UTC().Equal(now) {
		t.Fatalf("archived_at = %s, want %s", archivedAt.UTC(), now)
	}
	if count := stack.archiveRowCount(t, taskID); count != 1 {
		t.Fatalf("archive rows = %d, want 1", count)
	}

	// T-B01: the frozen document must carry every 07 §3.7 key.
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, key := range []string{"archived_at", "algorithm_version", "targets", "members", "items", "totals", "task", "member_progress"} {
		if _, ok := document[key]; !ok {
			t.Fatalf("snapshot missing key %q: %s", key, raw)
		}
	}
	snapshot, err := taskdomain.ParseSnapshot(raw)
	if err != nil {
		t.Fatalf("parse snapshot: %v", err)
	}
	if snapshot.AlgorithmVersion != taskdomain.SnapshotAlgorithmVersion {
		t.Fatalf("algorithm version = %q", snapshot.AlgorithmVersion)
	}
	if !snapshot.ArchivedAt.Equal(now) {
		t.Fatalf("snapshot archived_at = %s, want %s", snapshot.ArchivedAt, now)
	}
	if len(snapshot.Targets) != 1 || snapshot.Targets[0].TargetID != classID || snapshot.Targets[0].TargetType != taskdomain.TargetTypeClass {
		t.Fatalf("snapshot targets = %+v", snapshot.Targets)
	}
	if snapshot.Targets[0].Name != "计科2301" {
		t.Fatalf("snapshot target name = %q", snapshot.Targets[0].Name)
	}
	if snapshot.MemberCount() != 2 || snapshot.CompletedCount() != 1 {
		t.Fatalf("snapshot members/completed = %d/%d, want 2/1", snapshot.MemberCount(), snapshot.CompletedCount())
	}
	if len(snapshot.Items) != 3 {
		t.Fatalf("snapshot items = %d, want 3", len(snapshot.Items))
	}
	var problemItems, countItems, manualItems int
	for _, item := range snapshot.Items {
		switch item.Type {
		case taskdomain.ItemTypeProblem:
			problemItems++
			if item.Progress.Done != 1 {
				t.Fatalf("problem item done = %d, want 1", item.Progress.Done)
			}
		case taskdomain.ItemTypeCount:
			countItems++
			if item.Progress.Done != 1 {
				t.Fatalf("count item done = %d, want 1", item.Progress.Done)
			}
		case taskdomain.ItemTypeManual:
			manualItems++
			// Manual item is frozen with checked_by count 1 (07 §3.7 progress).
			if item.Progress.Done != 1 || item.Progress.Checked != 1 {
				t.Fatalf("manual item progress = %+v, want done=1 checked=1", item.Progress)
			}
		}
	}
	if problemItems != 1 || countItems != 1 || manualItems != 1 {
		t.Fatalf("snapshot item types = %d/%d/%d", problemItems, countItems, manualItems)
	}
	if snapshot.Totals != (taskdomain.Totals{Done: 3, Total: 6, Percent: 50}) {
		t.Fatalf("snapshot totals = %+v, want 3/6/50", snapshot.Totals)
	}
	aliceProgress, ok := snapshot.ProgressOf(aliceID)
	if !ok || !aliceProgress.Completed || aliceProgress.DoneItems != 3 {
		t.Fatalf("alice snapshot progress = %+v ok=%v", aliceProgress, ok)
	}
	bobProgress, ok := snapshot.ProgressOf(bobID)
	if !ok || bobProgress.Completed || bobProgress.DoneItems != 0 {
		t.Fatalf("bob snapshot progress = %+v ok=%v", bobProgress, ok)
	}

	// T-B02: only ACTIVE -> ARCHIVED, repeated archive is 409 and never writes a
	// second archive row.
	if _, err := stack.Service.Archive(ctx, admin, taskID); err == nil {
		t.Fatal("second archive must fail")
	} else {
		requireProblem(t, err, problem.FailedPrecondition, 409)
	}
	if count := stack.archiveRowCount(t, taskID); count != 1 {
		t.Fatalf("archive rows after repeat = %d, want 1", count)
	}
	// T-B04: no new manual checks after archiving.
	if _, err := stack.Service.ManualCheck(ctx, admin, taskapp.ManualCheckInput{
		TaskID: taskID, ItemID: manualItemID, UserID: bobID, Checked: true,
	}); err == nil {
		t.Fatal("manual check after archive must fail")
	} else {
		requireProblem(t, err, problem.FailedPrecondition, 409)
	}
	if count := stack.manualCheckCount(t, taskID); count != 1 {
		t.Fatalf("checks after archived write attempt = %d, want 1", count)
	}
}

// TestW4ArchivedReadsSnapshotOnly covers T-B03: statistics/progress/
// target-summary/Get freeze at archive time even when OJD facts and org
// membership change afterwards.
func TestW4ArchivedReadsSnapshotOnly(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	adminID, aliceID, bobID, carolID, leaderID := w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID(), w4NewUserID()
	classID := w4NewClassID()
	teamID := w4NewTeamID()
	for _, user := range []struct {
		id   string
		name string
		role string
	}{
		{adminID, "管理员", "ADMIN"}, {aliceID, "Alice", "STUDENT"}, {bobID, "Bob", "STUDENT"},
		{carolID, "Carol", "STUDENT"}, {leaderID, "Leader", "STUDENT"},
	} {
		org.addUser(user.id, user.name, user.role, "ACTIVE")
	}
	org.addClass(classID, "计科2304", []string{aliceID, bobID})
	org.addTeam(teamID, "Alpha", leaderID, []string{leaderID, aliceID})
	admin := w4Actor(adminID, authz.RoleAdmin, "管理员")
	alice := w4Actor(aliceID, authz.RoleStudent, "Alice")
	carol := w4Actor(carolID, authz.RoleStudent, "Carol")
	leader := w4Actor(leaderID, authz.RoleStudent, "Leader")

	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	classTask, err := stack.Service.Create(ctx, admin, w4ClassInput(classID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "100-a", ProblemName: "A"},
		{Type: "COUNT", TargetCount: w4CountPtr(1)},
	}))
	requireNoError(t, err, "create class task")
	stack.seedSolved(t, aliceID, "CODEFORCES", "100-A", start.Add(-time.Hour))
	stack.seedSubmission(t, aliceID, "CODEFORCES", "c1", "k1", "AC", start.Add(time.Hour))

	before, err := stack.Service.Statistics(ctx, admin, classTask.ID)
	requireNoError(t, err, "statistics before archive")
	if before.CompletedMembers != 1 || before.TotalMembers != 2 {
		t.Fatalf("before archive = %d/%d, want 1/2", before.CompletedMembers, before.TotalMembers)
	}
	if _, err := stack.Service.Archive(ctx, admin, classTask.ID); err != nil {
		t.Fatalf("archive class task: %v", err)
	}

	// After archive: give bob the same facts and move him out of the class; add
	// carol to the class. None of this may change the frozen numbers.
	stack.seedSolved(t, bobID, "CODEFORCES", "100-A", start.Add(-time.Hour))
	stack.seedSubmission(t, bobID, "CODEFORCES", "b1", "k1", "AC", start.Add(time.Hour))
	org.setClassMembers(classID, []string{aliceID, carolID})

	after, err := stack.Service.Statistics(ctx, admin, classTask.ID)
	requireNoError(t, err, "statistics after archive")
	if !after.FromSnapshot {
		t.Fatal("archived statistics must set FromSnapshot")
	}
	if after.TotalMembers != before.TotalMembers || after.CompletedMembers != before.CompletedMembers || after.CompletionRate != before.CompletionRate {
		t.Fatalf("archived statistics changed: before=%+v after=%+v", before, after)
	}
	if len(after.Items) != len(before.Items) {
		t.Fatalf("item count changed: before=%d after=%d", len(before.Items), len(after.Items))
	}
	for index, item := range after.Items {
		if item.Done != before.Items[index].Done || item.Label != before.Items[index].Label {
			t.Fatalf("archived item %s changed: before=%+v after=%+v", item.ItemID, before.Items[index], item)
		}
	}

	detail, err := stack.Service.Get(ctx, admin, classTask.ID)
	requireNoError(t, err, "archived detail")
	if !detail.Archived || detail.TotalMembers != 2 || detail.CompletedMembers != 1 {
		t.Fatalf("archived detail = %+v", detail)
	}
	if len(detail.Task.Items) != 2 || len(detail.Task.Targets) != 1 {
		t.Fatalf("archived detail items/targets = %d/%d", len(detail.Task.Items), len(detail.Task.Targets))
	}
	// alice left the class but is a frozen member: progress still served.
	aliceMatrix, err := stack.Service.Progress(ctx, alice, classTask.ID)
	requireNoError(t, err, "archived alice progress")
	aliceRow, ok := progressMember(aliceMatrix, aliceID)
	if !ok || !aliceRow.Completed {
		t.Fatalf("frozen member progress lost after class change: %+v", aliceRow)
	}
	if !aliceMatrix.FromSnapshot {
		t.Fatal("archived progress must set FromSnapshot")
	}
	// carol joined the class after archiving; she is not a snapshot member.
	if _, err := stack.Service.Progress(ctx, carol, classTask.ID); err == nil {
		t.Fatal("non-snapshot member must not read archived progress")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}

	summary, err := stack.Service.TargetSummary(ctx, admin, "CLASS", classID, taskapp.TargetSummaryQuery{Status: "all"})
	requireNoError(t, err, "target summary")
	if summary.TargetName != "计科2304" {
		t.Fatalf("target name = %q", summary.TargetName)
	}
	row := findTargetSummaryRow(t, summary.Rows, classTask.ID)
	if row.TotalMembers != 2 || row.DoneMembers != 1 || row.ItemCount != 2 {
		t.Fatalf("archived target summary = %+v, want total=2 done=1 items=2", row)
	}

	// Team-target task: leaving the team after archive must not change its numbers.
	teamTask, err := stack.Service.Create(ctx, leader, taskdomain.CreateInput{
		Title: "W4 团队任务", StartAt: start, DueAt: due,
		Items:   []taskdomain.ItemInput{{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "400-a", ProblemName: "A"}},
		Targets: []taskdomain.TargetInput{{Type: "TEAM", ID: teamID}},
	})
	requireNoError(t, err, "create team task")
	stack.seedSolved(t, aliceID, "CODEFORCES", "400-A", start.Add(-time.Hour))
	if _, err := stack.Service.Archive(ctx, admin, teamTask.ID); err != nil {
		t.Fatalf("archive team task: %v", err)
	}
	org.removeTeamMember(teamID, aliceID)
	aliceTeamMatrix, err := stack.Service.Progress(ctx, alice, teamTask.ID)
	requireNoError(t, err, "archived team progress after leave")
	aliceTeamRow, ok := progressMember(aliceTeamMatrix, aliceID)
	if !ok || !aliceTeamRow.Completed {
		t.Fatalf("frozen team member progress lost after leaving: %+v", aliceTeamRow)
	}
	teamSummary, err := stack.Service.TargetSummary(ctx, admin, "TEAM", teamID, taskapp.TargetSummaryQuery{Status: "all"})
	requireNoError(t, err, "team target summary")
	teamRow := findTargetSummaryRow(t, teamSummary.Rows, teamTask.ID)
	if teamRow.TotalMembers != 2 || teamRow.DoneMembers != 1 {
		t.Fatalf("team summary after leave = %+v, want total=2 done=1", teamRow)
	}
}

func findTargetSummaryRow(t *testing.T, rows []taskapp.TargetSummaryRow, taskID string) taskapp.TargetSummaryRow {
	t.Helper()
	for _, row := range rows {
		if row.TaskID == taskID {
			return row
		}
	}
	t.Fatalf("task %s missing from target summary: %+v", taskID, rows)
	return taskapp.TargetSummaryRow{}
}

// TestW4UpdateArchivesAndCreates covers T-B06.
func TestW4UpdateArchivesAndCreates(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stack := newTaskStack(t, now)
	org := stack.Org
	ctx := context.Background()

	studentID, otherID := w4NewUserID(), w4NewUserID()
	org.addUser(studentID, "Student", "STUDENT", "ACTIVE")
	org.addUser(otherID, "Other", "STUDENT", "ACTIVE")
	student := w4Actor(studentID, authz.RoleStudent, "Student")
	other := w4Actor(otherID, authz.RoleStudent, "Other")

	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	created, err := stack.Service.Create(ctx, student, w4UserInput(studentID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "1-a", ProblemName: "A"},
	}))
	requireNoError(t, err, "create")
	oldID := created.ID

	updated, err := stack.Service.Update(ctx, student, oldID, w4UserInput(studentID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "1-b", ProblemName: "B"},
	}))
	requireNoError(t, err, "update")
	if updated.ArchivedTaskID != oldID {
		t.Fatalf("archived task id = %s, want %s", updated.ArchivedTaskID, oldID)
	}
	if updated.Task.ID == oldID {
		t.Fatal("update must create a new task id")
	}
	if status := stack.taskStatus(t, oldID); status != taskdomain.StatusArchived {
		t.Fatalf("old task status = %q, want ARCHIVED", status)
	}
	if status := stack.taskStatus(t, updated.Task.ID); status != taskdomain.StatusActive {
		t.Fatalf("new task status = %q, want ACTIVE", status)
	}
	if count := stack.archiveRowCount(t, oldID); count != 1 {
		t.Fatalf("old task archive rows = %d, want 1", count)
	}
	if count := stack.archiveRowCount(t, updated.Task.ID); count != 0 {
		t.Fatalf("new task must not be archived, rows = %d", count)
	}
	raw, _, _ := stack.archiveRow(t, oldID)
	snapshot, err := taskdomain.ParseSnapshot(raw)
	requireNoError(t, err, "parse old snapshot")
	if snapshot.Task.ID != oldID {
		t.Fatalf("snapshot task id = %s, want %s", snapshot.Task.ID, oldID)
	}
	if len(snapshot.Items) != 1 || snapshot.Items[0].ProblemKey != "1-A" {
		t.Fatalf("snapshot froze wrong items: %+v", snapshot.Items)
	}

	// Updating an archived task is 409; a different student cannot touch the task.
	if _, err := stack.Service.Update(ctx, student, oldID, w4UserInput(studentID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "1-c"},
	})); err == nil {
		t.Fatal("update of archived task must fail")
	} else {
		requireProblem(t, err, problem.FailedPrecondition, 409)
	}
	if _, err := stack.Service.Update(ctx, other, updated.Task.ID, w4UserInput(otherID, start, due, []taskdomain.ItemInput{
		{Type: "PROBLEM", Platform: "CodeForces", ProblemKey: "2-a"},
	})); err == nil {
		t.Fatal("non-owner update must fail")
	} else {
		requireProblem(t, err, problem.PermissionDenied, 403)
	}
}
