//go:build integration

package service

// 二期任务系统集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（migrations/0001_v1_baseline.sql）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestTaskIntegration ./app/core_data/internal/service
//
// 覆盖验收要求：布置前 AC 自动打钩、刷题量窗口去重且边界 [start,due)、过期/窗口外不计、
// 人工覆盖优先与撤销回自动、力扣指定题拒绝、权限矩阵（学生/组长/助教/管理员/教师）、
// 归档快照可查（转班后本人仍可查旧记录）、归档不进红点、导出与统计同口径。
//
// 组织数据用 fakeTaskOrgBridge 模拟 user 模块（任务系统只通过 contracts.OrgBridge 访问组织），
// 本文件不直接读 user 模块的表；任务/判定/快照表均用真实 PG 验证 SQL 行为。

import (
	"context"
	"database/sql"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	migrate2 "jufe-algo/app/common/data/migrate"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/migrations"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// fakeTaskOrgBridge 是 contracts.UserBridge 的测试替身：组织关系用内存 map 模拟 user 模块。
type fakeTaskOrgBridge struct {
	users   map[int64]contracts.OrgUser
	classes map[int64]contracts.ClassBrief
	teams   map[int64]contracts.TeamBrief
}

var _ contracts.UserBridge = (*fakeTaskOrgBridge)(nil)

func (f *fakeTaskOrgBridge) GetUserOrg(_ context.Context, userID int64) (*contracts.OrgUser, error) {
	user, ok := f.users[userID]
	if !ok {
		return nil, nil
	}
	copied := user
	return &copied, nil
}

func (f *fakeTaskOrgBridge) GetUserOrgs(_ context.Context, userIDs []int64) (map[int64]contracts.OrgUser, error) {
	result := make(map[int64]contracts.OrgUser, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := f.users[userID]; ok {
			result[userID] = user
		}
	}
	return result, nil
}

func (f *fakeTaskOrgBridge) ListClassMembers(_ context.Context, classID int64) ([]contracts.OrgUser, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		if class.Type == "elective" {
			if user.ElectiveClassID == classID {
				result = append(result, user)
			}
		} else if user.ClassID == classID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeTaskOrgBridge) ListTeamMembers(_ context.Context, teamID int64) ([]contracts.OrgUser, error) {
	if _, ok := f.teams[teamID]; !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		if user.TeamID == teamID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeTaskOrgBridge) GetClassBrief(_ context.Context, classID int64) (*contracts.ClassBrief, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	copied := class
	return &copied, nil
}

func (f *fakeTaskOrgBridge) GetTeamBrief(_ context.Context, teamID int64) (*contracts.TeamBrief, error) {
	team, ok := f.teams[teamID]
	if !ok {
		return nil, nil
	}
	copied := team
	return &copied, nil
}

// ListRankingSnapshot 模拟 B5 排行榜组织快照：返回全部班级/active 团队/参与榜单的用户。
func (f *fakeTaskOrgBridge) ListRankingSnapshot(_ context.Context) (*contracts.OrgRankingSnapshot, error) {
	classes := make([]contracts.ClassBrief, 0, len(f.classes))
	for _, class := range f.classes {
		classes = append(classes, class)
	}
	teams := make([]contracts.TeamBrief, 0, len(f.teams))
	for _, team := range f.teams {
		if team.Status == "active" {
			teams = append(teams, team)
		}
	}
	users := make([]contracts.OrgUser, 0, len(f.users))
	for _, user := range f.users {
		if user.RoleID == 3 || user.IsTest || user.Status != "active" {
			continue
		}
		users = append(users, user)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].UserID < users[j].UserID })
	sort.Slice(classes, func(i, j int) bool { return classes[i].ClassID < classes[j].ClassID })
	sort.Slice(teams, func(i, j int) bool { return teams[i].TeamID < teams[j].TeamID })
	return &contracts.OrgRankingSnapshot{Classes: classes, Teams: teams, Users: users}, nil
}

// ListTeamsByLeaderClass 模拟「队长当前属于该班」的 active 团队列表。
func (f *fakeTaskOrgBridge) ListTeamsByLeaderClass(_ context.Context, classID int64) ([]contracts.TeamBrief, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	result := make([]contracts.TeamBrief, 0)
	for _, team := range f.teams {
		if team.Status != "active" {
			continue
		}
		leader, ok := f.users[team.LeaderID]
		if !ok {
			continue
		}
		column := leader.ClassID
		if class.Type == "elective" {
			column = leader.ElectiveClassID
		}
		if column == classID {
			result = append(result, team)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].TeamID < result[j].TeamID })
	return result, nil
}

func (f *fakeTaskOrgBridge) GetUsersByIDs(_ context.Context, userIDs []int64) (map[int64]contracts.UserBrief, error) {
	result := make(map[int64]contracts.UserBrief, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := f.users[userID]; ok {
			result[userID] = contracts.UserBrief{
				UserID: user.UserID, Username: user.Username, Name: user.Name, RoleID: user.RoleID,
			}
		}
	}
	return result, nil
}

func (f *fakeTaskOrgBridge) GetUserBrief(_ context.Context, userID int64) (*contracts.UserBrief, error) {
	user, ok := f.users[userID]
	if !ok {
		return nil, nil
	}
	return &contracts.UserBrief{UserID: user.UserID, Username: user.Username, Name: user.Name, RoleID: user.RoleID}, nil
}

func (f *fakeTaskOrgBridge) ValidatePluginToken(context.Context, string, string) (*contracts.PluginTokenInfo, error) {
	return nil, contracts.ErrPluginTokenInvalid
}

// openTaskIntegrationDB 连接测试库、跑迁移并清空任务相关表。
func openTaskIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过任务系统集成测试")
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate2.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	if err := resetTaskIntegrationTables(sqlDB); err != nil {
		t.Fatalf("清理任务测试表失败: %v", err)
	}
	return gdb
}

func resetTaskIntegrationTables(db *sql.DB) error {
	_, err := db.Exec("TRUNCATE task_snapshots, task_item_checks, task_targets, task_items, tasks, " +
		"submit_logs, user_solved_problems, spider_sync_statuses RESTART IDENTITY CASCADE")
	return err
}

// newTaskIntegrationEnv 构造测试用户/班级/团队与任务服务。
func newTaskIntegrationEnv(t *testing.T) (*gorm.DB, *fakeTaskOrgBridge, *TaskService, context.Context, context.Context) {
	t.Helper()
	db := openTaskIntegrationDB(t)
	bridge := &fakeTaskOrgBridge{
		users: map[int64]contracts.OrgUser{
			// 1/2 在行政班 10；1 还是团队 30 的组长；3 在选班班 20。
			1:   {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID7: "0256853", StudentID10: "2202506853", ClassID: 10, TeamID: 30, TeamRole: "leader"},
			2:   {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "active", StudentID7: "0256854", StudentID10: "2202506854", ClassID: 10},
			3:   {UserID: 3, Username: "stu3", Name: "王五", RoleID: 0, Status: "active", StudentID7: "0256855", StudentID10: "2202506855", ElectiveClassID: 20},
			100: {UserID: 100, Username: "teacher", Name: "王老师", RoleID: 3, Status: "active"},
			200: {UserID: 200, Username: "admin", Name: "管理员", RoleID: 2, Status: "active"},
			300: {UserID: 300, Username: "coach", Name: "助教", RoleID: 1, Status: "active", ElectiveClassID: 20},
			999: {UserID: 999, Username: "leader31", Name: "别队组长", RoleID: 0, Status: "active", TeamID: 31, TeamRole: "leader"},
		},
		classes: map[int64]contracts.ClassBrief{
			10: {ClassID: 10, Type: "admin", Name: "软件工程 231 班", Status: "active"},
			20: {ClassID: 20, Type: "elective", Name: "算法竞赛 1 班", Status: "active"},
		},
		teams: map[int64]contracts.TeamBrief{
			30: {TeamID: 30, Name: "梦之队", LeaderID: 1, Status: "active"},
			31: {TeamID: 31, Name: "别动队", LeaderID: 999, Status: "active"},
		},
	}
	service := NewTaskService(&data.Data{DB: db}, bridge)
	teacherCtx := taskCtx(100, 3)
	adminCtx := taskCtx(200, 2)
	return db, bridge, service, teacherCtx, adminCtx
}

// taskCtx 构造登录态上下文。
func taskCtx(userID int64, role int) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: userID, RoleID: role})
}

func mustTaskCode(t *testing.T, err error, want int, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 期望错误码 %d，实际成功", label, want)
	}
	if got := kerrors.Code(err); got != want {
		t.Fatalf("%s: 错误码 = %d, want %d (err=%v)", label, got, want, err)
	}
}

func mustTaskErrNil(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: 期望成功，实际报错: %v", label, err)
	}
}

// createTaskFixture 通过服务创建任务并返回任务 ID。
func createTaskFixture(t *testing.T, service *TaskService, ctx context.Context, title string, startAt, dueAt time.Time, targets []TaskTargetInput, items []TaskItemInput) int64 {
	t.Helper()
	reply, err := service.Create(ctx, &TaskCreateRequest{
		Title:       title,
		Description: "测试任务",
		StartAt:     startAt.Unix(),
		DueAt:       dueAt.Unix(),
		Targets:     targets,
		Items:       items,
	})
	mustTaskErrNil(t, err, "创建任务")
	if reply.Data.TaskID <= 0 {
		t.Fatalf("创建任务返回非法 taskId: %+v", reply)
	}
	return reply.Data.TaskID
}

// seedSolved 写入 user_solved_problems（指定题自动判定数据源）。
func seedSolved(t *testing.T, db *gorm.DB, userID int64, platform, problemKey string, firstAC time.Time) {
	t.Helper()
	row := &model.UserSolvedProblem{
		UserID: userID, Platform: platform, ProblemKey: problemKey,
		ProblemName: problemKey, FirstAcTime: firstAC,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 user_solved_problems 失败: %v", err)
	}
}

// seedSubmit 写入 submit_logs（刷题量自动判定数据源）。
func seedSubmit(t *testing.T, db *gorm.DB, userID int64, platform, problemKey, verdict string, at time.Time) {
	t.Helper()
	row := &model.SubmitLog{
		Platform: platform, UserID: userID,
		SubmitID:    platform + "-" + problemKey + "-" + at.Format("150405.000000000"),
		ProblemName: problemKey, ProblemKey: problemKey,
		Language: "GNU C++17", Verdict: verdict, RawStatus: verdict, Time: at,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 submit_logs 失败: %v", err)
	}
}

func findItemID(t *testing.T, service *TaskService, ctx context.Context, taskID int64, itemType string) int64 {
	t.Helper()
	detail, err := service.Detail(ctx, &TaskDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "获取任务详情")
	for _, item := range detail.Data.Items {
		if item.ItemType == itemType {
			return item.ID
		}
	}
	t.Fatalf("任务 %d 中找不到类型为 %s 的 item", taskID, itemType)
	return 0
}

// TestTaskIntegrationJudgmentAndManualOverride 覆盖判定口径与人工覆盖优先级。
func TestTaskIntegrationJudgmentAndManualOverride(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-time.Hour)
	due := now.Add(time.Hour)

	taskID := createTaskFixture(t, service, teacherCtx, "第一周训练", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{
			{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A", ProblemName: "Theatre Square"},
			{ItemType: "count", TargetCount: 2},
			{ItemType: "manual", ManualTitle: "参加训练赛"},
		})
	// 布置前的生涯 AC 也算（1A 在任务开始前就 AC 过）。
	seedSolved(t, db, 1, "CodeForces", "1-A Theatre Square", start.Add(-72*time.Hour))
	// user1 窗口内 2 道不同题 AC、1 条 WA；窗口外 AC 不计。
	seedSubmit(t, db, 1, "CodeForces", "2A", "AC", start.Add(10*time.Minute))
	seedSubmit(t, db, 1, "CodeForces", "3A", "AC", start.Add(20*time.Minute))
	seedSubmit(t, db, 1, "CodeForces", "4A", "WA", start.Add(30*time.Minute))
	seedSubmit(t, db, 1, "CodeForces", "5A", "AC", due.Add(time.Hour))
	seedSubmit(t, db, 1, "CodeForces", "6A", "AC", start.Add(-time.Minute))
	// user2 窗口内只有 1 道题 AC（刷题量差 1 题）。
	seedSubmit(t, db, 2, "AtCoder", "abc100_a", "AC", start.Add(15*time.Minute))

	stats, err := service.Stats(teacherCtx, &TaskStatsRequest{TaskID: taskID})
	mustTaskErrNil(t, err, "获取任务统计")
	if stats.Data.TotalMembers != 2 || stats.Data.CompletedMembers != 0 {
		t.Fatalf("统计成员数错误: %+v", stats.Data)
	}
	if len(stats.Data.Items) != 3 {
		t.Fatalf("统计 item 数 = %d, want 3", len(stats.Data.Items))
	}
	doneCounts := map[string]int{}
	for _, item := range stats.Data.Items {
		doneCounts[item.ItemType] = item.DoneCount
	}
	if doneCounts["problem"] != 1 || doneCounts["count"] != 1 || doneCounts["manual"] != 0 {
		t.Fatalf("分项完成人数错误: %+v", doneCounts)
	}
	if len(stats.Data.Unfinished) != 2 {
		t.Fatalf("未完成名单长度 = %d, want 2", len(stats.Data.Unfinished))
	}
	// user1 已完成指定题+刷题量，缺手动项。
	for _, member := range stats.Data.Unfinished {
		if member.UserID == 1 {
			if member.DoneItems != 2 || len(member.MissingItems) != 1 || member.MissingItems[0].ItemType != "manual" {
				t.Fatalf("user1 未完成明细错误: %+v", member)
			}
		}
	}

	// 学生详情：我的进度 = 2/3。
	studentCtx := taskCtx(1, 0)
	detail, err := service.Detail(studentCtx, &TaskDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "学生查看任务详情")
	if detail.Data.MyProgress == nil || detail.Data.MyProgress.DoneItems != 2 || detail.Data.MyProgress.Done || detail.Data.MyProgress.TotalItems != 3 {
		t.Fatalf("学生进度错误: %+v", detail.Data.MyProgress)
	}
	if detail.Data.Targets[0].Members != 2 || detail.Data.Targets[0].TargetName != "软件工程 231 班" {
		t.Fatalf("任务对象解析错误: %+v", detail.Data.Targets)
	}

	// 红点：user1/user2 都还未完成该任务。
	badge1, err := service.Badge(taskCtx(1, 0))
	mustTaskErrNil(t, err, "user1 红点")
	if badge1.Data.Count != 1 {
		t.Fatalf("user1 红点 = %d, want 1", badge1.Data.Count)
	}

	// 教师手动确认 user2 三项，全部完成。
	manualItemID := findItemID(t, service, teacherCtx, taskID, "manual")
	countItemID := findItemID(t, service, teacherCtx, taskID, "count")
	problemItemID := findItemID(t, service, teacherCtx, taskID, "problem")
	for _, itemID := range []int64{manualItemID, countItemID, problemItemID} {
		reply, manualErr := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: itemID, UserID: 2, Done: true, Note: "线下确认"})
		mustTaskErrNil(t, manualErr, "教师手动确认")
		if !reply.Data.Done {
			t.Fatalf("手动确认后应为完成: %+v", reply.Data)
		}
	}
	badge2, err := service.Badge(taskCtx(2, 0))
	mustTaskErrNil(t, err, "user2 红点")
	if badge2.Data.Count != 0 {
		t.Fatalf("user2 全部完成后红点 = %d, want 0", badge2.Data.Count)
	}

	// 人工确认优先于自动判定：user1 指定题本来就是自动完成，撤销人工覆盖后回自动。
	if _, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: problemItemID, UserID: 1, Done: true}); err != nil {
		t.Fatalf("覆盖 user1 指定题失败: %v", err)
	}
	undo, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: problemItemID, UserID: 1, Done: false})
	mustTaskErrNil(t, err, "撤销 user1 人工确认")
	if !undo.Data.Done || undo.Data.Source != "auto" {
		t.Fatalf("撤销人工确认后应回落到自动判定: %+v", undo.Data)
	}
	// user2 指定题撤销人工确认后，自动未 AC → 未完成。
	undo2, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: problemItemID, UserID: 2, Done: false})
	mustTaskErrNil(t, err, "撤销 user2 人工确认")
	if undo2.Data.Done || undo2.Data.Source != "none" {
		t.Fatalf("撤销后自动未命中应为未完成: %+v", undo2.Data)
	}
	badge2, err = service.Badge(taskCtx(2, 0))
	mustTaskErrNil(t, err, "user2 撤销后红点")
	if badge2.Data.Count != 1 {
		t.Fatalf("user2 撤销后红点 = %d, want 1", badge2.Data.Count)
	}
}

// TestTaskIntegrationLegacyKeyAlignment 覆盖 Phase 2 判定对齐：
// 旧版含题名 key（1-A Game）、手填题号（1850A）、canonical key（1679-B）三种输入都能判中。
func TestTaskIntegrationLegacyKeyAlignment(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	taskID := createTaskFixture(t, service, teacherCtx, "题号归一任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{
			{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1850A"},
			{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1679-B"},
			{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1-A Game"},
		})
	// user1 的 AC 落库为旧版含题名 key；user2 只做了其中两题。
	seedSolved(t, db, 1, "CodeForces", "1850-A Digits Sum", start.Add(-2*time.Hour))
	seedSolved(t, db, 1, "CodeForces", "1679-B Monumental", start.Add(-2*time.Hour))
	seedSolved(t, db, 1, "CodeForces", "1-A Theatre Square", start.Add(-2*time.Hour))
	seedSolved(t, db, 2, "CodeForces", "1850-A Digits Sum", start.Add(-2*time.Hour))
	seedSolved(t, db, 2, "CodeForces", "1679-B Monumental", start.Add(-2*time.Hour))

	done, err := service.Detail(taskCtx(1, 0), &TaskDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "user1 任务详情")
	if done.Data.MyProgress == nil || !done.Data.MyProgress.Done {
		t.Fatalf("user1 三种题号形态都应判中: %+v", done.Data.MyProgress)
	}
	partial, err := service.Detail(taskCtx(2, 0), &TaskDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "user2 任务详情")
	if partial.Data.MyProgress == nil || partial.Data.MyProgress.Done || partial.Data.MyProgress.DoneItems != 2 {
		t.Fatalf("user2 应只完成 2/3: %+v", partial.Data.MyProgress)
	}
}

// TestTaskIntegrationCountWindowBoundary 覆盖刷题量窗口 [start,due) 边界、去重与过期不延长。
func TestTaskIntegrationCountWindowBoundary(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-2 * time.Hour)
	due := now.Add(-time.Hour) // 任务已过期：窗口不再延长

	taskID := createTaskFixture(t, service, teacherCtx, "过期刷题量", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{{ItemType: "count", TargetCount: 2}})

	seedSubmit(t, db, 1, "CodeForces", "1A", "AC", start)                     // 左闭：计入
	seedSubmit(t, db, 1, "CodeForces", "1A", "AC", start.Add(30*time.Minute)) // 同题重复：去重
	seedSubmit(t, db, 1, "CodeForces", "2A", "AC", start.Add(59*time.Minute)) // 窗口内：计入
	seedSubmit(t, db, 1, "CodeForces", "3A", "AC", due)                       // 右开：不计
	seedSubmit(t, db, 1, "CodeForces", "4A", "AC", start.Add(-time.Second))   // 开始前：不计
	seedSubmit(t, db, 2, "NowCoder", "1001", "AC", start.Add(10*time.Minute)) // 只有 1 题

	stats, err := service.Stats(teacherCtx, &TaskStatsRequest{TaskID: taskID})
	mustTaskErrNil(t, err, "获取过期任务统计")
	doneCount := stats.Data.Items[0].DoneCount
	if doneCount != 1 {
		t.Fatalf("刷题量达标人数 = %d, want 1（user1 窗口内去重 2 题达标，user2 只有 1 题）", doneCount)
	}
	// 过期后过期窗口外新 AC 不计：再插一条窗口后的 AC 不改变结果。
	seedSubmit(t, db, 2, "NowCoder", "1002", "AC", due.Add(time.Minute))
	stats, err = service.Stats(teacherCtx, &TaskStatsRequest{TaskID: taskID})
	mustTaskErrNil(t, err, "重新获取统计")
	if stats.Data.Items[0].DoneCount != 1 {
		t.Fatalf("窗口外 AC 不应计入，达标人数 = %d", stats.Data.Items[0].DoneCount)
	}
}

// TestTaskIntegrationPermissionMatrix 覆盖学生/组长/助教/管理员/教师 × 对象与手动项矩阵。
func TestTaskIntegrationPermissionMatrix(t *testing.T) {
	_, _, service, teacherCtx, adminCtx := newTaskIntegrationEnv(t)
	now := time.Now().UTC()
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	problemItem := TaskItemInput{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"}
	manualItem := TaskItemInput{ItemType: "manual", ManualTitle: "签到"}

	studentCtx := taskCtx(1, 0)
	coachCtx := taskCtx(300, 1)
	// 学生不能布置班级任务。
	_, err := service.Create(studentCtx, &TaskCreateRequest{Title: "班级任务", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "class", TargetID: 10}}, Items: []TaskItemInput{problemItem}})
	mustTaskCode(t, err, 403, "学生建班级任务")
	// 学生不能创建手动项。
	_, err = service.Create(studentCtx, &TaskCreateRequest{Title: "手动", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "user", TargetID: 1}}, Items: []TaskItemInput{manualItem}})
	mustTaskCode(t, err, 403, "学生建手动项")
	// 学生个人任务只允许自己。
	_, err = service.Create(studentCtx, &TaskCreateRequest{Title: "给别人", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "user", TargetID: 2}}, Items: []TaskItemInput{problemItem}})
	mustTaskCode(t, err, 403, "学生给他人布置个人任务")
	// 学生自建个人任务允许。
	personalID := createTaskFixture(t, service, studentCtx, "我的任务", start, due,
		[]TaskTargetInput{{TargetType: "user", TargetID: 1}}, []TaskItemInput{problemItem})
	badge, err := service.Badge(studentCtx)
	mustTaskErrNil(t, err, "自建任务红点")
	if badge.Data.Count != 0 {
		t.Fatalf("自建任务不应计入红点: %d", badge.Data.Count)
	}
	// 组长可给本队建任务；非组长不行。
	teamTaskID := createTaskFixture(t, service, studentCtx, "队内任务", start, due,
		[]TaskTargetInput{{TargetType: "team", TargetID: 30}}, []TaskItemInput{problemItem})
	if teamTaskID <= 0 {
		t.Fatal("组长建团队任务失败")
	}
	_, err = service.Create(studentCtx, &TaskCreateRequest{Title: "别队", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "team", TargetID: 31}}, Items: []TaskItemInput{problemItem}})
	mustTaskCode(t, err, 403, "组长建其他团队任务")
	// 学生不能手动确认。
	_, err = service.ManualCheck(studentCtx, &TaskManualCheckRequest{TaskID: teamTaskID, ItemID: 1, UserID: 1, Done: true})
	mustTaskCode(t, err, 403, "学生手动确认")
	// 助教只能给本人选班班建任务，且不能建团队任务。
	_, err = service.Create(coachCtx, &TaskCreateRequest{Title: "其他班", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "class", TargetID: 10}}, Items: []TaskItemInput{problemItem}})
	mustTaskCode(t, err, 403, "助教建其他班任务")
	_, err = service.Create(coachCtx, &TaskCreateRequest{Title: "团队", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "team", TargetID: 30}}, Items: []TaskItemInput{problemItem}})
	mustTaskCode(t, err, 403, "助教建团队任务")
	electiveTaskID := createTaskFixture(t, service, coachCtx, "选班班任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 20}},
		[]TaskItemInput{problemItem, manualItem})
	// 助教可确认自己选班班学生（user3），不能确认别班学生（user1）。
	classTaskID := createTaskFixture(t, service, teacherCtx, "行政班任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}}, []TaskItemInput{manualItem})
	classManualItemID := findItemID(t, service, teacherCtx, classTaskID, "manual")
	electiveManualItemID := findItemID(t, service, teacherCtx, electiveTaskID, "manual")
	if _, err := service.ManualCheck(coachCtx, &TaskManualCheckRequest{TaskID: electiveTaskID, ItemID: electiveManualItemID, UserID: 3, Done: true}); err != nil {
		t.Fatalf("助教确认本班学生失败: %v", err)
	}
	_, err = service.ManualCheck(coachCtx, &TaskManualCheckRequest{TaskID: classTaskID, ItemID: classManualItemID, UserID: 1, Done: true})
	mustTaskCode(t, err, 403, "助教确认别班学生")
	// 管理员/教师全对象可建、可手动确认。
	adminTaskID := createTaskFixture(t, service, adminCtx, "管理员任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}, {TargetType: "team", TargetID: 30}, {TargetType: "user", TargetID: 2}},
		[]TaskItemInput{problemItem, manualItem})
	adminManualItemID := findItemID(t, service, teacherCtx, adminTaskID, "manual")
	if _, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: adminTaskID, ItemID: adminManualItemID, UserID: 2, Done: true}); err != nil {
		t.Fatalf("教师手动确认失败: %v", err)
	}
	// 力扣不能出现在指定题（候选字符串已定死判定数据源）。
	_, err = service.Create(teacherCtx, &TaskCreateRequest{Title: "力扣指定题", StartAt: start.Unix(), DueAt: due.Unix(),
		Targets: []TaskTargetInput{{TargetType: "class", TargetID: 10}},
		Items:   []TaskItemInput{{ItemType: "problem", Platform: "LeetCode", ProblemKey: "1"}}})
	mustTaskCode(t, err, 400, "力扣指定题")
	// 非管理角色不能看统计/导出。
	_, err = service.Stats(studentCtx, &TaskStatsRequest{TaskID: personalID})
	mustTaskCode(t, err, 403, "学生看任务统计")
	_, err = service.Export(studentCtx, &TaskExportRequest{TaskID: personalID})
	mustTaskCode(t, err, 403, "学生导出任务")
	// 后台任务列表仅管理员。
	_, err = service.AdminList(teacherCtx, &TaskAdminListRequest{})
	mustTaskCode(t, err, 403, "教师看后台任务列表")
	if _, err := service.AdminList(adminCtx, &TaskAdminListRequest{}); err != nil {
		t.Fatalf("管理员查看后台任务列表失败: %v", err)
	}
	// 学生组长归档自己创建的团队任务后，归档详情只能看到本人记录（不看他人学号）。
	leaderTaskID := createTaskFixture(t, service, studentCtx, "组长归档任务", start, due,
		[]TaskTargetInput{{TargetType: "team", TargetID: 30}}, []TaskItemInput{problemItem})
	if _, err := service.Archive(studentCtx, &TaskArchiveRequest{TaskID: leaderTaskID}); err != nil {
		t.Fatalf("组长归档本队任务失败: %v", err)
	}
	leaderArchive, err := service.ArchiveDetail(studentCtx, &TaskArchiveDetailRequest{ID: leaderTaskID})
	mustTaskErrNil(t, err, "组长查看归档详情")
	if _, ok := leaderArchive.Data.Snapshot.(*taskSnapshotMemberView); !ok {
		t.Fatalf("非管理角色创建者应返回裁剪快照, got %T", leaderArchive.Data.Snapshot)
	}
}

// TestTaskIntegrationArchiveSnapshot 覆盖归档快照、转班后旧记录可查、归档不进红点/列表。
func TestTaskIntegrationArchiveSnapshot(t *testing.T) {
	db, bridge, service, teacherCtx, adminCtx := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	taskID := createTaskFixture(t, service, teacherCtx, "归档任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{
			{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"},
			{ItemType: "manual", ManualTitle: "交作业"},
		})
	seedSolved(t, db, 1, "CodeForces", "1-A Theatre Square", start.Add(-24*time.Hour))
	manualItemID := findItemID(t, service, teacherCtx, taskID, "manual")
	if _, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: manualItemID, UserID: 1, Done: true}); err != nil {
		t.Fatalf("归档前手动确认失败: %v", err)
	}
	badgeBefore, err := service.Badge(taskCtx(2, 0))
	mustTaskErrNil(t, err, "归档前红点")
	if badgeBefore.Data.Count != 1 {
		t.Fatalf("归档前红点 = %d, want 1（user2 未完成）", badgeBefore.Data.Count)
	}
	archiveReply, err := service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: taskID})
	mustTaskErrNil(t, err, "归档任务")
	if archiveReply.Data.AlreadyArchived {
		t.Fatal("首次归档不应返回 alreadyArchived")
	}
	// 幂等：重复归档返回 alreadyArchived。
	again, err := service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: taskID})
	mustTaskErrNil(t, err, "重复归档")
	if !again.Data.AlreadyArchived {
		t.Fatal("重复归档应返回 alreadyArchived")
	}
	// 数据库里必须有快照 payload（JSONB）。
	var snapshotCount int64
	if err := db.Model(&model.TaskSnapshot{}).Where("task_id = ?", taskID).Count(&snapshotCount).Error; err != nil || snapshotCount != 1 {
		t.Fatalf("归档快照数 = %d err=%v, want 1", snapshotCount, err)
	}
	// 归档后不进红点、不进「我收到的」。
	badgeAfter, err := service.Badge(taskCtx(2, 0))
	mustTaskErrNil(t, err, "归档后红点")
	if badgeAfter.Data.Count != 0 {
		t.Fatalf("归档后红点 = %d, want 0", badgeAfter.Data.Count)
	}
	listAfter, err := service.List(taskCtx(2, 0), &TaskListRequest{Scope: "mine"})
	mustTaskErrNil(t, err, "归档后任务列表")
	for _, item := range listAfter.Data.List {
		if item.ID == taskID {
			t.Fatal("归档任务不应出现在「我收到的」列表")
		}
	}
	// 模拟转班：user1 离开行政班 10（任务对象按当前成员实时解析）。
	deleteOrgUserClass(bridge, 1)

	// 转班后普通详情 403，但归档快照仍可查本人旧记录。
	_, err = service.Detail(taskCtx(1, 0), &TaskDetailRequest{ID: taskID})
	mustTaskCode(t, err, 403, "转班后看普通详情")
	archiveDetail, err := service.ArchiveDetail(taskCtx(1, 0), &TaskArchiveDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "转班后查看归档详情")
	selfView, ok := archiveDetail.Data.Snapshot.(*taskSnapshotMemberView)
	if !ok {
		t.Fatalf("学生归档详情应返回裁剪快照, got %T", archiveDetail.Data.Snapshot)
	}
	if selfView.Member == nil || selfView.Member.UserID != 1 || !selfView.Member.Done || selfView.Member.DoneItems != 2 {
		t.Fatalf("学生本人归档记录错误: %+v", selfView.Member)
	}
	// 教师看全量快照（含全部成员）。
	teacherDetail, err := service.ArchiveDetail(teacherCtx, &TaskArchiveDetailRequest{ID: taskID})
	mustTaskErrNil(t, err, "教师查看归档详情")
	fullPayload, ok := teacherDetail.Data.Snapshot.(*taskSnapshotPayload)
	if !ok {
		t.Fatalf("教师归档详情应返回全量快照, got %T", teacherDetail.Data.Snapshot)
	}
	if len(fullPayload.Members) != 2 || fullPayload.Summary.TotalMembers != 2 {
		t.Fatalf("全量快照成员数错误: %+v", fullPayload.Summary)
	}
	if fullPayload.Summary.CompletedMembers != 1 {
		t.Fatalf("全量快照完成人数 = %d, want 1", fullPayload.Summary.CompletedMembers)
	}
	// 管理员后台列表能按归档状态查到该任务。
	adminList, err := service.AdminList(adminCtx, &TaskAdminListRequest{Status: "archived"})
	mustTaskErrNil(t, err, "后台归档任务列表")
	found := false
	for _, item := range adminList.Data.List {
		if item.ID == taskID && item.Status == "archived" {
			found = true
		}
	}
	if !found {
		t.Fatal("后台任务列表未找到归档任务")
	}
	// 归档任务不能再手动确认。
	_, err = service.ManualCheck(teacherCtx, &TaskManualCheckRequest{TaskID: taskID, ItemID: manualItemID, UserID: 2, Done: true})
	mustTaskCode(t, err, 409, "归档后手动确认")
}

// TestTaskIntegrationArchiveDetailMissingSnapshot 回归 nil bug：归档快照缺失必须返回 5xx，不能 200 空响应。
func TestTaskIntegrationArchiveDetailMissingSnapshot(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	taskID := createTaskFixture(t, service, teacherCtx, "缺快照任务", now.Add(-time.Hour), now.Add(time.Hour),
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{{ItemType: "manual", ManualTitle: "交作业"}})
	if _, err := service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: taskID}); err != nil {
		t.Fatalf("归档任务失败: %v", err)
	}
	if err := db.Exec("DELETE FROM task_snapshots WHERE task_id = ?", taskID).Error; err != nil {
		t.Fatalf("删除快照失败: %v", err)
	}
	if _, err := service.ArchiveDetail(teacherCtx, &TaskArchiveDetailRequest{ID: taskID}); kerrors.Code(err) != 500 {
		t.Fatalf("快照缺失应返回 500，实际 err=%v", err)
	}
}

// deleteOrgUserClass 模拟学生转班：清空行政班归属。
func deleteOrgUserClass(bridge *fakeTaskOrgBridge, userID int64) {
	user, ok := bridge.users[userID]
	if !ok {
		return
	}
	user.ClassID = 0
	bridge.users[userID] = user
}

// TestTaskIntegrationUpdateAndExport 覆盖「修改=旧任务归档+新建」与 CSV 导出同口径。
func TestTaskIntegrationUpdateAndExport(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	oldTaskID := createTaskFixture(t, service, teacherCtx, "旧任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{{ItemType: "manual", ManualTitle: "旧手动项"}})
	seedSolved(t, db, 1, "CodeForces", "1-A Theatre Square", start.Add(-time.Hour))
	updateReply, err := service.Update(teacherCtx, &TaskUpdateRequest{
		TaskID: oldTaskID,
		TaskCreateRequest: TaskCreateRequest{
			Title: "新任务", Description: "改期", StartAt: start.Unix(), DueAt: due.Unix(),
			Targets: []TaskTargetInput{{TargetType: "class", TargetID: 10}},
			Items:   []TaskItemInput{{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"}},
		},
	})
	mustTaskErrNil(t, err, "修改任务")
	if updateReply.Data.TaskID == oldTaskID || updateReply.Data.TaskID <= 0 {
		t.Fatalf("修改任务返回值错误: %+v", updateReply.Data)
	}
	oldTask, err := service.dal.GetTask(context.Background(), oldTaskID)
	mustTaskErrNil(t, err, "读取旧任务")
	if oldTask == nil || oldTask.Status != model.TaskStatusArchived {
		t.Fatalf("旧任务应已归档: %+v", oldTask)
	}
	if _, err := service.ArchiveDetail(teacherCtx, &TaskArchiveDetailRequest{ID: oldTaskID}); err != nil {
		t.Fatalf("修改后旧任务归档快照不可查: %v", err)
	}
	// 导出：行数 = 班级成员数（2），列含学号与分项完成标记。
	export, err := service.Export(teacherCtx, &TaskExportRequest{TaskID: updateReply.Data.TaskID})
	mustTaskErrNil(t, err, "导出任务 CSV")
	if len(export.Rows) != 2 {
		t.Fatalf("导出数据行数 = %d, want 2", len(export.Rows))
	}
	if len(export.Header) != 7+1 {
		t.Fatalf("导出表头列数 = %d, want 8: %v", len(export.Header), export.Header)
	}
	studentIDs := map[string]bool{}
	for _, row := range export.Rows {
		studentIDs[row[0]] = true
	}
	if !studentIDs["0256853"] || !studentIDs["0256854"] {
		t.Fatalf("导出学号列错误: %v", studentIDs)
	}
	// user1 指定题自动完成（生涯 AC），导出行完成状态应为已完成。
	completedRows := 0
	for _, row := range export.Rows {
		if row[3] == "已完成" {
			completedRows++
		}
	}
	if completedRows != 1 {
		t.Fatalf("导出已完成行数 = %d, want 1", completedRows)
	}
}

// TestTaskIntegrationConcurrentArchiveManualCheck 回归 P0 并发竞态：
// Archive 与 ManualCheck 并发时，checks 不会落在「快照构建」与「归档提交」之间而丢失。
//
// 不变量：
//  1. 归档后手动确认必须 409；
//  2. 快照恰好 1 份；
//  3. 只要 task_item_checks 里存在某 (user,item) 确认，归档快照中该成员该 item 必须为完成；
//     不存在确认时快照中该 item 不得因人工确认而完成（只能由自动判定决定）。
func TestTaskIntegrationConcurrentArchiveManualCheck(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	studentCtx := taskCtx(1, 0)

	const iterations = 5
	for i := 0; i < iterations; i++ {
		taskID := createTaskFixture(t, service, teacherCtx, "并发归档任务", start, due,
			[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
			[]TaskItemInput{
				{ItemType: "manual", ManualTitle: "并发确认项"},
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"},
			})
		manualItemID := findItemID(t, service, teacherCtx, taskID, "manual")

		startBarrier := make(chan struct{})
		var wg sync.WaitGroup
		archiveErrs := make(chan error, 1)
		manualErrs := make(chan error, 8)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier
			_, err := service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: taskID})
			archiveErrs <- err
		}()
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier
				_, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{
					TaskID: taskID, ItemID: manualItemID, UserID: 1, Done: true, Note: "并发确认",
				})
				manualErrs <- err
			}()
		}
		close(startBarrier)
		wg.Wait()
		close(archiveErrs)
		close(manualErrs)
		mustTaskErrNil(t, <-archiveErrs, "并发归档")
		manualSucceeded := 0
		for err := range manualErrs {
			if err == nil {
				manualSucceeded++
				continue
			}
			if code := kerrors.Code(err); code != 409 {
				t.Fatalf("并发人工确认只允许成功或 409，实际 %d: %v", code, err)
			}
		}
		// 归档后再次人工确认必须被拒。
		_, err := service.ManualCheck(teacherCtx, &TaskManualCheckRequest{
			TaskID: taskID, ItemID: manualItemID, UserID: 1, Done: true,
		})
		mustTaskCode(t, err, 409, "归档后人工确认")

		// 快照恰好一份，且 checks 与快照一致（不丢确认）。
		var snapshotCount int64
		if err := db.Model(&model.TaskSnapshot{}).Where("task_id = ?", taskID).Count(&snapshotCount).Error; err != nil || snapshotCount != 1 {
			t.Fatalf("归档快照数 = %d err=%v, want 1", snapshotCount, err)
		}
		var checkCount int64
		if err := db.Model(&model.TaskItemCheck{}).
			Where("task_id = ? AND item_id = ? AND user_id = ?", taskID, manualItemID, 1).
			Count(&checkCount).Error; err != nil {
			t.Fatalf("查询 checks 失败: %v", err)
		}
		if checkCount > 1 {
			t.Fatalf("同一 item+user 的 checks 行数 = %d, want ≤1", checkCount)
		}
		var snapshot model.TaskSnapshot
		if err := db.WithContext(context.Background()).Where("task_id = ?", taskID).First(&snapshot).Error; err != nil {
			t.Fatalf("读取归档快照失败: %v", err)
		}
		payload, err := parseTaskSnapshot(snapshot.Payload)
		if err != nil {
			t.Fatalf("解析归档快照失败: %v", err)
		}
		var member *taskSnapshotMember
		for j := range payload.Members {
			if payload.Members[j].UserID == 1 {
				member = &payload.Members[j]
				break
			}
		}
		if member == nil {
			t.Fatalf("归档快照缺少成员 user1: %+v", payload.Members)
		}
		manualDoneInSnapshot := false
		for _, itemResult := range member.Items {
			if itemResult.ItemID == manualItemID {
				manualDoneInSnapshot = itemResult.Done && itemResult.Source == "manual"
			}
		}
		if checkCount == 1 && !manualDoneInSnapshot {
			t.Fatalf("迭代 %d：check 已提交但快照漏了这次人工确认（manualDoneInSnapshot=%v）", i, manualDoneInSnapshot)
		}
		if checkCount == 0 && manualSucceeded > 0 {
			t.Fatalf("迭代 %d：人工确认返回成功但 checks 与快照都没有", i)
		}
		// 归档任务不进红点（教师视角无红点；用学生视角验证该任务不再计入）。
		badge, badgeErr := service.Badge(studentCtx)
		mustTaskErrNil(t, badgeErr, "归档后学生红点")
		if badge.Data.Count != 0 {
			t.Fatalf("迭代 %d：归档任务不应计入红点，count=%d", i, badge.Data.Count)
		}
	}
}

// TestTaskIntegrationArchiveWaitsForInFlightManualCheck 确定性回归 P0 并发竞态：
// 模拟「人工确认事务已锁住任务行但尚未提交」时 Archive 到达——Archive 必须在 tasks 行锁上等待，
// 等人工确认提交后再构建快照，因此快照必须包含这次确认（旧实现先在事务外构建快照会漏掉）。
func TestTaskIntegrationArchiveWaitsForInFlightManualCheck(t *testing.T) {
	db, _, service, teacherCtx, _ := newTaskIntegrationEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	start, due := now.Add(-time.Hour), now.Add(time.Hour)
	taskID := createTaskFixture(t, service, teacherCtx, "锁内快照任务", start, due,
		[]TaskTargetInput{{TargetType: "class", TargetID: 10}},
		[]TaskItemInput{{ItemType: "manual", ManualTitle: "锁内确认项"}})
	manualItemID := findItemID(t, service, teacherCtx, taskID, "manual")

	// 模拟一个「正在提交中的人工确认」：先锁住 tasks 行，稍后再写 checks 并提交。
	inflight := db.Begin()
	if inflight.Error != nil {
		t.Fatalf("开启人工确认事务失败: %v", inflight.Error)
	}
	var locked model.Task
	if err := inflight.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", taskID).First(&locked).Error; err != nil {
		inflight.Rollback()
		t.Fatalf("人工确认事务锁任务行失败: %v", err)
	}

	archiveDone := make(chan error, 1)
	go func() {
		_, err := service.Archive(teacherCtx, &TaskArchiveRequest{TaskID: taskID})
		archiveDone <- err
	}()
	// 给 Archive 足够时间走到 SELECT ... FOR UPDATE 并阻塞（若未加锁会直接完成）。
	select {
	case err := <-archiveDone:
		inflight.Rollback()
		t.Fatalf("Archive 未等待在途人工确认事务即返回（err=%v），说明未在事务内先锁任务行", err)
	case <-time.After(300 * time.Millisecond):
		// 预期：Archive 仍阻塞在行锁上。
	}
	// 在持有行锁的事务里写入人工确认，然后提交。
	check := &model.TaskItemCheck{
		TaskID: taskID, ItemID: manualItemID, UserID: 1,
		CheckedBy: 100, Note: "在途确认", CheckedAt: time.Now().UTC(),
	}
	if err := inflight.Create(check).Error; err != nil {
		inflight.Rollback()
		t.Fatalf("在途事务写入人工确认失败: %v", err)
	}
	if err := inflight.Commit().Error; err != nil {
		t.Fatalf("提交在途人工确认失败: %v", err)
	}
	if err := <-archiveDone; err != nil {
		t.Fatalf("等待人工确认提交后归档失败: %v", err)
	}

	var snapshot model.TaskSnapshot
	if err := db.Where("task_id = ?", taskID).First(&snapshot).Error; err != nil {
		t.Fatalf("读取归档快照失败: %v", err)
	}
	payload, err := parseTaskSnapshot(snapshot.Payload)
	if err != nil {
		t.Fatalf("解析归档快照失败: %v", err)
	}
	var member *taskSnapshotMember
	for i := range payload.Members {
		if payload.Members[i].UserID == 1 {
			member = &payload.Members[i]
			break
		}
	}
	if member == nil {
		t.Fatalf("归档快照缺少成员 user1: %+v", payload.Members)
	}
	for _, itemResult := range member.Items {
		if itemResult.ItemID != manualItemID {
			continue
		}
		if !itemResult.Done || itemResult.Source != "manual" {
			t.Fatalf("归档快照漏了在途人工确认: %+v", itemResult)
		}
		return
	}
	t.Fatalf("归档快照缺少手动项 itemId=%d", manualItemID)
}
