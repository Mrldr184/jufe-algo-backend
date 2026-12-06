package service

// 二期任务规则层单测：三类 item 形态、目标对象、时间窗、分页/状态过滤、权限矩阵、缓存 key。
// 全部无 DB 依赖，表驱动覆盖 spec §8.2/§8.3 的判定口径与权限矩阵。

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func testTaskSession(role int, userID int64) *auth.Session {
	return &auth.Session{UserID: userID, RoleID: role}
}

func TestNormalizeTaskItems(t *testing.T) {
	tests := []struct {
		name      string
		input     []TaskItemInput
		wantErr   bool
		hasManual bool
		check     func(t *testing.T, items []model.TaskItem)
	}{
		{
			name:  "指定题 CodeForces 合法",
			input: []TaskItemInput{{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A", ProblemName: "Theatre Square"}},
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 1 || items[0].ItemType != model.TaskItemTypeProblem || items[0].ProblemKey != "1-A" {
					t.Fatalf("指定题解析错误: %+v", items)
				}
			},
		},
		{
			name:  "手填题号归一为 canonical key",
			input: []TaskItemInput{{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1679B"}},
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 1 || items[0].ProblemKey != "1679-B" {
					t.Fatalf("手填题号归一错误: %+v", items)
				}
			},
		},
		{
			name:  "旧版含题名题号归一 + 自动补题名",
			input: []TaskItemInput{{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1679-B Monumental"}},
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 1 || items[0].ProblemKey != "1679-B" || items[0].ProblemName != "Monumental" {
					t.Fatalf("旧版题号归一错误: %+v", items)
				}
			},
		},
		{
			name: "指定题五个完整流水平台均合法",
			input: []TaskItemInput{
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"},
				{ItemType: "problem", Platform: "AtCoder", ProblemKey: "abc100_a"},
				{ItemType: "problem", Platform: "NowCoder", ProblemKey: "1001"},
				{ItemType: "problem", Platform: "LuoGu", ProblemKey: "P1001"},
				{ItemType: "problem", Platform: "QOJ", ProblemKey: "1000"},
			},
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 5 {
					t.Fatalf("期望 5 个指定题，实际 %d", len(items))
				}
			},
		},
		{
			name:    "力扣不能做指定题（无完整流水）",
			input:   []TaskItemInput{{ItemType: "problem", Platform: "LeetCode", ProblemKey: "1"}},
			wantErr: true,
		},
		{
			name:    "未知平台不能做指定题",
			input:   []TaskItemInput{{ItemType: "problem", Platform: "CodeChef", ProblemKey: "1"}},
			wantErr: true,
		},
		{
			name:    "指定题缺题号",
			input:   []TaskItemInput{{ItemType: "problem", Platform: "CodeForces"}},
			wantErr: true,
		},
		{
			name: "重复指定题拒绝",
			input: []TaskItemInput{
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"},
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1A"},
			},
			wantErr: true,
		},
		{
			name: "手填与规范题号重复也拒绝",
			input: []TaskItemInput{
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1679B"},
				{ItemType: "problem", Platform: "CodeForces", ProblemKey: "1679-B"},
			},
			wantErr: true,
		},
		{
			name:  "刷题量合法",
			input: []TaskItemInput{{ItemType: "count", TargetCount: 10}},
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 1 || items[0].TargetCount == nil || *items[0].TargetCount != 10 {
					t.Fatalf("刷题量解析错误: %+v", items)
				}
			},
		},
		{
			name:    "刷题量目标必须大于 0",
			input:   []TaskItemInput{{ItemType: "count"}},
			wantErr: true,
		},
		{
			name:    "刷题量不限定平台",
			input:   []TaskItemInput{{ItemType: "count", TargetCount: 3, Platform: "CodeForces"}},
			wantErr: true,
		},
		{
			name:      "手动项合法且标记 hasManual",
			input:     []TaskItemInput{{ItemType: "manual", ManualTitle: "参加本周训练赛", ManualDesc: "截图发群里"}},
			hasManual: true,
			check: func(t *testing.T, items []model.TaskItem) {
				t.Helper()
				if len(items) != 1 || items[0].ManualTitle != "参加本周训练赛" {
					t.Fatalf("手动项解析错误: %+v", items)
				}
			},
		},
		{
			name:    "手动项缺标题",
			input:   []TaskItemInput{{ItemType: "manual"}},
			wantErr: true,
		},
		{
			name:    "未知 item 类型",
			input:   []TaskItemInput{{ItemType: "quiz"}},
			wantErr: true,
		},
		{
			name:    "空任务项",
			input:   nil,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, hasManual, err := normalizeTaskItems(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("期望参数错误，实际成功: %+v", items)
				}
				if code := kerrors.Code(err); code != 400 {
					t.Fatalf("期望 400，实际 %d (%v)", code, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望成功，实际报错: %v", err)
			}
			if hasManual != tt.hasManual {
				t.Fatalf("hasManual = %v, want %v", hasManual, tt.hasManual)
			}
			if tt.check != nil {
				tt.check(t, items)
			}
		})
	}
}

func TestNormalizeTaskTargets(t *testing.T) {
	tests := []struct {
		name    string
		input   []TaskTargetInput
		wantLen int
		wantErr bool
	}{
		{
			name: "混合对象去重",
			input: []TaskTargetInput{
				{TargetType: "class", TargetID: 1},
				{TargetType: "team", TargetID: 2},
				{TargetType: "user", TargetID: 3},
				{TargetType: "class", TargetID: 1},
			},
			wantLen: 3,
		},
		{name: "非法对象类型", input: []TaskTargetInput{{TargetType: "group", TargetID: 1}}, wantErr: true},
		{name: "非法对象 ID", input: []TaskTargetInput{{TargetType: "class", TargetID: 0}}, wantErr: true},
		{name: "空对象", input: nil, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targets, err := normalizeTaskTargets(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatal("期望参数错误，实际成功")
				}
				return
			}
			if err != nil {
				t.Fatalf("期望成功，实际报错: %v", err)
			}
			if len(targets) != tt.wantLen {
				t.Fatalf("对象数 = %d, want %d", len(targets), tt.wantLen)
			}
		})
	}
}

func TestNormalizeTaskWindow(t *testing.T) {
	now := time.Now().Unix()
	tests := []struct {
		name    string
		startAt int64
		dueAt   int64
		wantErr bool
	}{
		{name: "正常窗口", startAt: now, dueAt: now + 3600},
		{name: "零值", startAt: 0, dueAt: now + 3600, wantErr: true},
		{name: "截止早于开始", startAt: now + 3600, dueAt: now, wantErr: true},
		{name: "相等", startAt: now, dueAt: now, wantErr: true},
		{name: "超过 366 天", startAt: now, dueAt: now + 367*24*3600, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := normalizeTaskWindow(tt.startAt, tt.dueAt)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizeTaskScopeStatusAndPagination(t *testing.T) {
	if scope, err := normalizeTaskListScope(""); err != nil || scope != taskListScopeMine {
		t.Fatalf("默认 scope 应为 mine, got %q err=%v", scope, err)
	}
	if _, err := normalizeTaskListScope("all"); err == nil {
		t.Fatal("非法 scope 应返回 400")
	}
	if statuses, err := normalizeTaskStatusFilter("", taskStatusFilterActive); err != nil || len(statuses) != 1 || statuses[0] != model.TaskStatusActive {
		t.Fatalf("默认状态过滤错误: %v err=%v", statuses, err)
	}
	if statuses, err := normalizeTaskStatusFilter("all", ""); err != nil || len(statuses) != 2 {
		t.Fatalf("all 应返回两种状态: %v err=%v", statuses, err)
	}
	if _, err := normalizeTaskStatusFilter("deleted", ""); err == nil {
		t.Fatal("非法状态应返回 400")
	}
	page, pageSize := normalizeTaskPagination(0, 0)
	if page != 1 || pageSize != defaultTaskPageSize {
		t.Fatalf("分页默认值错误: page=%d pageSize=%d", page, pageSize)
	}
	_, pageSize = normalizeTaskPagination(1, 500)
	if pageSize != maxTaskPageSize {
		t.Fatalf("pageSize 上限应收敛到 %d, got %d", maxTaskPageSize, pageSize)
	}
}

func TestTaskItemDisplayTitle(t *testing.T) {
	targetCount := 5
	problem := &model.TaskItem{ItemType: model.TaskItemTypeProblem, Platform: "CodeForces", ProblemKey: "1A", ProblemName: "Theatre Square"}
	if got := taskItemDisplayTitle(problem); !strings.Contains(got, "CodeForces") || !strings.Contains(got, "1A") {
		t.Fatalf("指定题标题错误: %q", got)
	}
	count := &model.TaskItem{ItemType: model.TaskItemTypeCount, TargetCount: &targetCount}
	if got := taskItemDisplayTitle(count); !strings.Contains(got, "5") {
		t.Fatalf("刷题量标题错误: %q", got)
	}
	manual := &model.TaskItem{ItemType: model.TaskItemTypeManual, ManualTitle: "训练赛"}
	if got := taskItemDisplayTitle(manual); got != "训练赛" {
		t.Fatalf("手动项标题错误: %q", got)
	}
}

// TestTaskPermissionMatrix 逐角色覆盖 spec §3.2 / §8.3 的任务权限矩阵。
func TestTaskPermissionMatrix(t *testing.T) {
	const (
		roleStudent = 0
		roleCoach   = 1
		roleAdmin   = 2
		roleTeacher = 3
	)
	creatorTask := &model.Task{ID: 1, CreatorID: 100}
	otherTask := &model.Task{ID: 2, CreatorID: 999}
	tests := []struct {
		name           string
		role           int
		manual         bool
		classTarget    bool
		teamTarget     bool
		stats          bool
		export         bool
		ownerManage    bool
		strangerManage bool
		detailCreator  bool
		detailStaff    bool
		detailTarget   bool
		detailOther    bool
	}{
		{
			name: "学生", role: roleStudent,
			manual: false, classTarget: false, teamTarget: false, stats: false, export: false,
			ownerManage: true, strangerManage: false,
			detailCreator: true, detailStaff: false, detailTarget: true, detailOther: false,
		},
		{
			name: "助教", role: roleCoach,
			manual: true, classTarget: true, teamTarget: false, stats: true, export: true,
			ownerManage: true, strangerManage: false,
			detailCreator: true, detailStaff: true, detailTarget: true, detailOther: true,
		},
		{
			name: "管理员", role: roleAdmin,
			manual: true, classTarget: true, teamTarget: true, stats: true, export: true,
			ownerManage: true, strangerManage: true,
			detailCreator: true, detailStaff: true, detailTarget: true, detailOther: true,
		},
		{
			name: "教师", role: roleTeacher,
			manual: true, classTarget: true, teamTarget: true, stats: true, export: true,
			ownerManage: true, strangerManage: false,
			detailCreator: true, detailStaff: true, detailTarget: true, detailOther: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := testTaskSession(tt.role, 100)
			checks := []struct {
				label string
				got   bool
				want  bool
			}{
				{"手动项创建", canCreateManualItem(sess), tt.manual},
				{"班级对象", canCreateClassTarget(sess), tt.classTarget},
				{"团队对象", canCreateTeamTarget(sess), tt.teamTarget},
				{"统计", canViewTaskStats(sess), tt.stats},
				{"导出", sess.CanExportClassData(), tt.export},
				{"管理自己任务", canManageTask(sess, creatorTask), tt.ownerManage},
				{"管理别人任务", canManageTask(sess, otherTask), tt.strangerManage},
				{"详情-创建者", canViewTaskDetail(sess, creatorTask, false), tt.detailCreator},
				{"详情-管理角色", canViewTaskDetail(sess, otherTask, false), tt.detailStaff},
				{"详情-目标成员", canViewTaskDetail(sess, otherTask, true), tt.detailTarget},
			}
			for _, check := range checks {
				if check.got != check.want {
					t.Fatalf("%s = %v, want %v（role=%d）", check.label, check.got, check.want, tt.role)
				}
			}
		})
	}
}

func TestIsOrgMemberActive(t *testing.T) {
	if !isOrgMemberActive("active") {
		t.Fatal("active 应视为在读")
	}
	for _, status := range []string{"", "left", "graduated", "disabled"} {
		if isOrgMemberActive(status) {
			t.Fatalf("状态 %s 不应视为在读", status)
		}
	}
}

// TestTaskCacheKeys 覆盖缓存 key 红线：个人进度 key 必须含 userId；聚合 key 含 taskId+target。
func TestTaskCacheKeys(t *testing.T) {
	keyA := taskProgressCacheKey(5, 9)
	keyB := taskProgressCacheKey(5, 10)
	if keyA == keyB {
		t.Fatalf("不同用户的个人进度 key 不能相同: %s", keyA)
	}
	if !strings.Contains(keyA, ":5:9") || !strings.Contains(keyA, "v1") {
		t.Fatalf("个人进度 key 格式错误: %s", keyA)
	}
	if got := taskStatsCacheKey(5, "", 0); got != "task:stats:v1:5::0" {
		t.Fatalf("任务汇总 key 错误: %s", got)
	}
	if got := taskStatsCacheKey(5, "team", 7); got != "task:stats:v1:5:team:7" {
		t.Fatalf("对象统计 key 错误: %s", got)
	}
	targets := []model.TaskTarget{
		{TargetType: model.TaskTargetTypeClass, TargetID: 3},
		{TargetType: model.TaskTargetTypeTeam, TargetID: 7},
	}
	keys := taskStatsCacheKeysForTask(5, targets)
	if len(keys) != 3 {
		t.Fatalf("失效 key 数 = %d, want 3", len(keys))
	}
	joined := strings.Join(keys, ",")
	for _, want := range []string{"task:stats:v1:5::0", "task:stats:v1:5:class:3", "task:stats:v1:5:team:7"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("失效 key 缺少 %s: %v", want, keys)
		}
	}
}

func TestTaskProblemPlatformAllowlist(t *testing.T) {
	for _, platform := range []string{"CodeForces", "AtCoder", "NowCoder", "LuoGu", "QOJ"} {
		if !model.IsTaskProblemPlatform(platform) {
			t.Fatalf("平台 %s 应允许指定题", platform)
		}
	}
	for _, platform := range []string{"LeetCode", "CodeChef", "", "leetcode"} {
		if model.IsTaskProblemPlatform(platform) {
			t.Fatalf("平台 %q 不应允许指定题", platform)
		}
	}
}
