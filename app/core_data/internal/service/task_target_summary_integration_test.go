//go:build integration

package service

// 二期 B7 目标任务汇总集成测试（默认不参与 CI）：需要真实 PostgreSQL 16。
//
//	JUXFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestTaskTargetSummaryIntegration ./app/core_data/internal/service
//
// 覆盖：按班级/团队汇总任务、完成人数/完成率口径（复用 B3 判定引擎）、目标成员实时解析、
// status=active/archived/all 过滤、登录可读与未登录 401、非法参数、对象不存在 404、
// 人工确认后计数更新；组织数据用 fakeTaskOrgBridge（task_integration_test.go）。

import (
	"context"
	"testing"
	"time"

	"cwxu-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestTaskTargetSummaryIntegration(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)

	// 指定题：user1 已 AC（任务 1 完成 1/2）；user1+user2 都 AC（任务 3 完成 2/2）。
	seedSolved(t, db, 1, "CodeForces", "p1", now.Add(-2*time.Hour))
	seedSolved(t, db, 1, "CodeForces", "p3", now.Add(-2*time.Hour))
	seedSolved(t, db, 2, "CodeForces", "p3", now.Add(-2*time.Hour))

	problemItem := func(problemKey string) []TaskItemInput {
		return []TaskItemInput{{ItemType: "problem", Platform: "CodeForces", ProblemKey: problemKey}}
	}
	classTarget := []TaskTargetInput{{TargetType: "class", TargetID: 10}}
	teamTarget := []TaskTargetInput{{TargetType: "team", TargetID: 30}}

	task1 := createTaskFixture(t, service, teacherCtx, "任务1-指定题", now.Add(-time.Hour), now.Add(1*time.Hour), classTarget, problemItem("p1"))
	task2 := createTaskFixture(t, service, teacherCtx, "任务2-手动项", now.Add(-time.Hour), now.Add(2*time.Hour), classTarget,
		[]TaskItemInput{{ItemType: "manual", ManualTitle: "写总结"}})
	task3 := createTaskFixture(t, service, teacherCtx, "任务3-全完成", now.Add(-time.Hour), now.Add(3*time.Hour), classTarget, problemItem("p3"))
	teamTask := createTaskFixture(t, service, teacherCtx, "团队任务", now.Add(-time.Hour), now.Add(4*time.Hour), teamTarget, problemItem("p1"))

	// 1) 班级汇总（学生登录可读）：3 个 active 任务、按 due_at 降序、成员 2 人。
	studentCtx := taskCtx(1, 0)
	reply, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10})
	mustTaskErrNil(t, err, "班级任务汇总")
	if reply.Data.TargetType != "class" || reply.Data.TargetID != 10 || reply.Data.TargetName != "软件工程 231 班" {
		t.Fatalf("汇总对象信息 = %+v", reply.Data)
	}
	if reply.Data.Total != 3 || len(reply.Data.List) != 3 {
		t.Fatalf("班级任务数 = %d/%d, want 3", reply.Data.Total, len(reply.Data.List))
	}
	if reply.Data.List[0].TaskID != task3 || reply.Data.List[1].TaskID != task2 || reply.Data.List[2].TaskID != task1 {
		t.Fatalf("任务排序 = %+v, want [task3,task2,task1]（due_at 降序）", reply.Data.List)
	}
	byTask := make(map[int64]TaskTargetSummaryRow, len(reply.Data.List))
	for _, row := range reply.Data.List {
		byTask[row.TaskID] = row
	}
	if row := byTask[task1]; row.ItemCount != 1 || row.TotalMembers != 2 || row.DoneMembers != 1 || row.CompletionRate != 50 {
		t.Fatalf("task1 汇总 = %+v, want item1 total2 done1 rate50", row)
	}
	if row := byTask[task2]; row.ItemCount != 1 || row.TotalMembers != 2 || row.DoneMembers != 0 || row.CompletionRate != 0 {
		t.Fatalf("task2 汇总 = %+v, want 0/2 rate0", row)
	}
	if row := byTask[task3]; row.ItemCount != 1 || row.TotalMembers != 2 || row.DoneMembers != 2 || row.CompletionRate != 100 {
		t.Fatalf("task3 汇总 = %+v, want 2/2 rate100", row)
	}
	if row := byTask[task1]; row.Status != model.TaskStatusActive || row.StartAt <= 0 || row.DueAt <= 0 || row.Title != "任务1-指定题" {
		t.Fatalf("task1 字段 = %+v", row)
	}

	// 2) 人工确认后计数实时更新（复用 B3 判定 + 人工优先）。
	detail, err := service.Detail(teacherCtx, &TaskDetailRequest{ID: task2})
	mustTaskErrNil(t, err, "任务2 详情")
	var manualItemID int64
	for _, item := range detail.Data.Items {
		if item.ItemType == model.TaskItemTypeManual {
			manualItemID = item.ID
		}
	}
	if manualItemID <= 0 {
		t.Fatalf("任务2 找不到手动项: %+v", detail.Data.Items)
	}
	_, err = service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: task2, ItemID: manualItemID, UserID: 1, Done: true})
	mustTaskErrNil(t, err, "人工确认 task2/user1")
	reply, err = service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10})
	mustTaskErrNil(t, err, "人工确认后班级任务汇总")
	for _, row := range reply.Data.List {
		if row.TaskID == task2 && (row.DoneMembers != 1 || row.CompletionRate != 50) {
			t.Fatalf("人工确认后 task2 汇总 = %+v, want done1 rate50", row)
		}
	}

	// 3) 团队汇总：成员实时解析为 1 人。
	teamReply, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "team", TargetID: 30})
	mustTaskErrNil(t, err, "团队任务汇总")
	if teamReply.Data.TargetName != "梦之队" || teamReply.Data.Total != 1 {
		t.Fatalf("团队汇总 = %+v", teamReply.Data)
	}
	if row := teamReply.Data.List[0]; row.TaskID != teamTask || row.TotalMembers != 1 || row.DoneMembers != 1 || row.CompletionRate != 100 {
		t.Fatalf("团队任务行 = %+v, want 1/1 rate100", row)
	}

	// 4) status 过滤：归档 task1 后 active 不再包含、archived 只有它、all 返回全部。
	_, err = service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: task1})
	mustTaskErrNil(t, err, "归档 task1")
	activeReply, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10})
	mustTaskErrNil(t, err, "active 汇总")
	if activeReply.Data.Total != 2 {
		t.Fatalf("active 任务数 = %d, want 2", activeReply.Data.Total)
	}
	for _, row := range activeReply.Data.List {
		if row.TaskID == task1 {
			t.Fatalf("active 汇总不应包含已归档任务 task1: %+v", row)
		}
	}
	archivedReply, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10, Status: "archived"})
	mustTaskErrNil(t, err, "archived 汇总")
	if archivedReply.Data.Total != 1 || archivedReply.Data.List[0].TaskID != task1 || archivedReply.Data.List[0].Status != model.TaskStatusArchived {
		t.Fatalf("archived 汇总 = %+v, want only task1", archivedReply.Data)
	}
	allReply, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10, Status: "all"})
	mustTaskErrNil(t, err, "all 汇总")
	if allReply.Data.Total != 3 {
		t.Fatalf("all 任务数 = %d, want 3", allReply.Data.Total)
	}

	// 5) 权限/参数/对象不存在：未登录 401；非法 type/status 400；不存在班级/团队 404。
	if _, err := service.TargetSummary(context.Background(), &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 err=%v, want 401", err)
	}
	if _, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "user", TargetID: 1}); kerrors.Code(err) != 400 {
		t.Fatalf("targetType=user err=%v, want 400", err)
	}
	if _, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 10, Status: "bogus"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 status err=%v, want 400", err)
	}
	if _, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在班级 err=%v, want 404", err)
	}
	if _, err := service.TargetSummary(studentCtx, &TaskTargetSummaryRequest{TargetType: "team", TargetID: 999}); kerrors.Code(err) != 404 {
		t.Fatalf("不存在团队 err=%v, want 404", err)
	}
}
