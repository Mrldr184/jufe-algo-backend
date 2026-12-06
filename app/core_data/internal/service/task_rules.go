package service

// 二期任务系统纯规则层（spec §8；无 DB 依赖，便于表驱动单测）。
//
// 这里集中任务标题/时间窗/三类 item/对象/分页/状态过滤的校验与权限判定，
// service 层只负责组织 DB 与 contracts 调用；缓存 key 规则也在这里（含 userId 红线）。

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/problem"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

const (
	defaultTaskPageSize = 10
	maxTaskPageSize     = 50
	maxTaskPage         = 100000

	maxTaskTitleRunes       = 200
	maxTaskDescriptionRunes = 5000
	maxTaskItems            = 50
	maxTaskTargets          = 50
	maxManualTitleRunes     = 200
	maxManualDescRunes      = 2000
	maxProblemNameRunes     = 500
	maxProblemURLRunes      = 1024
	maxProblemKeyRunes      = 255
	maxTargetCount          = 100000
	maxTaskDuration         = 366 * 24 * time.Hour
	maxManualNoteRunes      = 200

	// taskCacheTTL 完成状态/统计的惰性计算缓存时间（spec §8.7：60s）。
	taskCacheTTL = time.Minute

	taskListScopeMine    = "mine"
	taskListScopeCreated = "created"

	taskStatusFilterActive   = "active"
	taskStatusFilterArchived = "archived"
	taskStatusFilterAll      = "all"
)

// TaskItemInput 是创建/修改任务时单个 item 的入参（三类字段共用，按 itemType 校验）。
type TaskItemInput struct {
	ItemType    string `json:"itemType"`
	Platform    string `json:"platform"`
	ProblemKey  string `json:"problemKey"`
	ProblemName string `json:"problemName"`
	ProblemURL  string `json:"problemUrl"`
	TargetCount int    `json:"targetCount"`
	ManualTitle string `json:"manualTitle"`
	ManualDesc  string `json:"manualDesc"`
}

// TaskTargetInput 是任务布置对象入参（一个任务可多选）。
type TaskTargetInput struct {
	TargetType string `json:"targetType"`
	TargetID   int64  `json:"targetId"`
}

// trimTaskTitle 校验并归一化任务标题（去首尾空白，1–200 字符）。
func trimTaskTitle(title string) (string, error) {
	trimmed := strings.TrimSpace(title)
	n := utf8.RuneCountInString(trimmed)
	if n == 0 {
		return "", kerrors.BadRequest("参数错误", "任务标题不能为空")
	}
	if n > maxTaskTitleRunes {
		return "", kerrors.BadRequest("参数错误", "任务标题不能超过 200 字")
	}
	return trimmed, nil
}

// normalizeTaskDescription 校验任务说明（允许为空；≤5000 字符）。
func normalizeTaskDescription(description string) (string, error) {
	trimmed := strings.TrimSpace(description)
	if utf8.RuneCountInString(trimmed) > maxTaskDescriptionRunes {
		return "", kerrors.BadRequest("参数错误", "任务说明不能超过 5000 字")
	}
	return trimmed, nil
}

// normalizeTaskWindow 把 unix 秒时间窗归一化为 UTC 时间；要求 due > start 且跨度 ≤366 天。
// 过期任务允许创建（用于补录/历史任务），宽限语义见 spec §8.4。
func normalizeTaskWindow(startAt, dueAt int64) (time.Time, time.Time, error) {
	if startAt <= 0 || dueAt <= 0 {
		return time.Time{}, time.Time{}, kerrors.BadRequest("参数错误", "任务开始/截止时间不能为空")
	}
	start := time.Unix(startAt, 0).UTC()
	due := time.Unix(dueAt, 0).UTC()
	if !due.After(start) {
		return time.Time{}, time.Time{}, kerrors.BadRequest("参数错误", "截止时间必须晚于开始时间")
	}
	if due.Sub(start) > maxTaskDuration {
		return time.Time{}, time.Time{}, kerrors.BadRequest("参数错误", "任务时间跨度不能超过 366 天")
	}
	return start, due, nil
}

// normalizeTaskItems 校验三类 item 的字段形态并转成模型；返回 items 与是否包含手动项。
// 口径（spec §8.2）：
//   - problem：platform + problem_key 必填，只允许有完整流水的 5 个平台（LeetCode 拒绝）；
//   - count：target_count 必填且 >0，不限定平台（平台字段必须为空）；
//   - manual：manual_title 必填，仅管理角色可建（角色校验在 service 层）。
func normalizeTaskItems(inputs []TaskItemInput) ([]model.TaskItem, bool, error) {
	if len(inputs) == 0 {
		return nil, false, kerrors.BadRequest("参数错误", "任务至少需要一个任务项")
	}
	if len(inputs) > maxTaskItems {
		return nil, false, kerrors.BadRequest("参数错误", "任务项不能超过 50 个")
	}
	items := make([]model.TaskItem, 0, len(inputs))
	hasManual := false
	seenProblem := make(map[string]struct{}, len(inputs))
	for i := range inputs {
		input := &inputs[i]
		item := model.TaskItem{}
		switch strings.TrimSpace(input.ItemType) {
		case model.TaskItemTypeProblem:
			platform := strings.TrimSpace(input.Platform)
			if platform == "" {
				return nil, false, kerrors.BadRequest("参数错误", "指定题必须选择平台")
			}
			if !model.IsTaskProblemPlatform(platform) {
				if platform == "LeetCode" {
					return nil, false, kerrors.BadRequest("参数错误", "力扣没有完整提交记录，只能用于刷题量或手动项")
				}
				return nil, false, kerrors.BadRequest("参数错误", "指定题只支持 CodeForces/AtCoder/牛客/洛谷/QOJ")
			}
			rawKey := strings.TrimSpace(input.ProblemKey)
			if rawKey == "" {
				return nil, false, kerrors.BadRequest("参数错误", "指定题必须填写题号")
			}
			// Phase 2：手填题号/旧版含题名 key 统一收敛成 canonical key。
			problemKey := problem.UnifyKey(problem.Platform(platform), rawKey)
			if problemKey == "" {
				return nil, false, kerrors.BadRequest("参数错误", "指定题必须填写题号")
			}
			if utf8.RuneCountInString(problemKey) > maxProblemKeyRunes {
				return nil, false, kerrors.BadRequest("参数错误", "题号过长")
			}
			if input.TargetCount != 0 {
				return nil, false, kerrors.BadRequest("参数错误", "指定题不能设置刷题量")
			}
			problemName := strings.TrimSpace(input.ProblemName)
			if problemName == "" {
				// 兼容旧格式：CF/牛客粘贴「1679-B 题名」时把空格后的内容当题名。
				if idx := strings.IndexAny(rawKey, " 	"); idx > 0 {
					problemName = strings.TrimSpace(rawKey[idx:])
				}
			}
			if utf8.RuneCountInString(problemName) > maxProblemNameRunes {
				return nil, false, kerrors.BadRequest("参数错误", "题名过长")
			}
			problemURL := strings.TrimSpace(input.ProblemURL)
			if problemURL != "" && !strings.HasPrefix(problemURL, "http://") && !strings.HasPrefix(problemURL, "https://") {
				return nil, false, kerrors.BadRequest("参数错误", "题目链接必须以 http(s):// 开头")
			}
			if utf8.RuneCountInString(problemURL) > maxProblemURLRunes {
				return nil, false, kerrors.BadRequest("参数错误", "题目链接过长")
			}
			dedupeKey := platform + "\x00" + problemKey
			if _, ok := seenProblem[dedupeKey]; ok {
				return nil, false, kerrors.BadRequest("参数错误", "同一道题不能重复添加")
			}
			seenProblem[dedupeKey] = struct{}{}
			item.ItemType = model.TaskItemTypeProblem
			item.Platform = platform
			item.ProblemKey = problemKey
			item.ProblemName = problemName
			item.ProblemURL = problemURL
		case model.TaskItemTypeCount:
			if input.TargetCount <= 0 {
				return nil, false, kerrors.BadRequest("参数错误", "刷题量目标必须大于 0")
			}
			if input.TargetCount > maxTargetCount {
				return nil, false, kerrors.BadRequest("参数错误", "刷题量目标过大")
			}
			if strings.TrimSpace(input.Platform) != "" || strings.TrimSpace(input.ProblemKey) != "" {
				return nil, false, kerrors.BadRequest("参数错误", "刷题量项不限定平台和题号")
			}
			targetCount := input.TargetCount
			item.ItemType = model.TaskItemTypeCount
			item.TargetCount = &targetCount
		case model.TaskItemTypeManual:
			manualTitle := strings.TrimSpace(input.ManualTitle)
			if manualTitle == "" {
				return nil, false, kerrors.BadRequest("参数错误", "手动项必须填写标题")
			}
			if utf8.RuneCountInString(manualTitle) > maxManualTitleRunes {
				return nil, false, kerrors.BadRequest("参数错误", "手动项标题不能超过 200 字")
			}
			manualDesc := strings.TrimSpace(input.ManualDesc)
			if utf8.RuneCountInString(manualDesc) > maxManualDescRunes {
				return nil, false, kerrors.BadRequest("参数错误", "手动项说明不能超过 2000 字")
			}
			hasManual = true
			item.ItemType = model.TaskItemTypeManual
			item.ManualTitle = manualTitle
			item.ManualDesc = manualDesc
		default:
			return nil, false, kerrors.BadRequest("参数错误", "任务项类型仅支持 problem/count/manual")
		}
		item.Sort = i
		items = append(items, item)
	}
	return items, hasManual, nil
}

// normalizeTaskTargets 校验任务对象（class/team/user）并按 (type,id) 去重。
func normalizeTaskTargets(inputs []TaskTargetInput) ([]model.TaskTarget, error) {
	if len(inputs) == 0 {
		return nil, kerrors.BadRequest("参数错误", "任务至少需要一个布置对象")
	}
	if len(inputs) > maxTaskTargets {
		return nil, kerrors.BadRequest("参数错误", "布置对象不能超过 50 个")
	}
	targets := make([]model.TaskTarget, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	for i := range inputs {
		input := &inputs[i]
		targetType := strings.TrimSpace(input.TargetType)
		switch targetType {
		case model.TaskTargetTypeClass, model.TaskTargetTypeTeam, model.TaskTargetTypeUser:
		default:
			return nil, kerrors.BadRequest("参数错误", "布置对象类型仅支持 class/team/user")
		}
		if input.TargetID <= 0 {
			return nil, kerrors.BadRequest("参数错误", "布置对象 ID 非法")
		}
		key := targetType + ":" + strconv.FormatInt(input.TargetID, 10)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		targets = append(targets, model.TaskTarget{TargetType: targetType, TargetID: input.TargetID})
	}
	return targets, nil
}

// normalizeTaskListScope 归一化任务列表范围：mine（默认，我收到的）/ created（我布置的）。
func normalizeTaskListScope(scope string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", taskListScopeMine:
		return taskListScopeMine, nil
	case taskListScopeCreated:
		return taskListScopeCreated, nil
	default:
		return "", kerrors.BadRequest("参数错误", "scope 仅支持 mine/created")
	}
}

// normalizeTaskStatusFilter 归一化状态过滤：active（默认）/archived/all。
// 「我收到的」始终只看 active（归档任务不再展示且不进红点）；created/all 用本函数。
func normalizeTaskStatusFilter(status, fallback string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "":
		status = fallback
	}
	switch status {
	case taskStatusFilterActive:
		return []string{model.TaskStatusActive}, nil
	case taskStatusFilterArchived:
		return []string{model.TaskStatusArchived}, nil
	case taskStatusFilterAll:
		return []string{model.TaskStatusActive, model.TaskStatusArchived}, nil
	default:
		return nil, kerrors.BadRequest("参数错误", "status 仅支持 active/archived/all")
	}
}

// normalizeTaskPagination 收敛分页参数（pageSize ≤50，与排行榜一致）。
func normalizeTaskPagination(page, pageSize int64) (int64, int64) {
	if page < 1 {
		page = 1
	}
	if page > maxTaskPage {
		page = maxTaskPage
	}
	if pageSize < 1 {
		pageSize = defaultTaskPageSize
	}
	if pageSize > maxTaskPageSize {
		pageSize = maxTaskPageSize
	}
	return page, pageSize
}

// taskItemDisplayTitle 返回 item 的展示标题（CSV/统计/快照通用）。
func taskItemDisplayTitle(item *model.TaskItem) string {
	if item == nil {
		return ""
	}
	switch item.ItemType {
	case model.TaskItemTypeProblem:
		if item.ProblemName != "" {
			return item.Platform + " " + item.ProblemKey + " " + item.ProblemName
		}
		return item.Platform + " " + item.ProblemKey
	case model.TaskItemTypeCount:
		if item.TargetCount != nil {
			return "刷题量 ≥ " + strconv.FormatInt(int64(*item.TargetCount), 10) + " 题"
		}
		return "刷题量"
	case model.TaskItemTypeManual:
		return item.ManualTitle
	default:
		return ""
	}
}

// isTaskStaff 教师/助教/管理员（任务统计、导出、手动确认的角色门槛）。
func isTaskStaff(sess *auth.Session) bool {
	return sess != nil && sess.CanManualConfirmTask()
}

// canCreateManualItem 手动项只能由教师/助教/管理员创建（学生/组长禁止，spec §8.3）。
func canCreateManualItem(sess *auth.Session) bool {
	return isTaskStaff(sess)
}

// canCreateClassTarget 班级任务对象：管理员/教师/助教可建（助教的班级范围在 service 层再收窄）。
func canCreateClassTarget(sess *auth.Session) bool {
	return sess != nil && sess.CanCreateClassTask()
}

// canCreateTeamTarget 团队任务对象：管理员/教师可建；组长（学生）只能建本队，在 service 层校验。
func canCreateTeamTarget(sess *auth.Session) bool {
	return sess != nil && (sess.IsAdmin() || sess.IsTeacher())
}

// canManageTask 归档/修改任务：创建者本人或管理员（教师/助教不能动别人的任务）。
func canManageTask(sess *auth.Session, task *model.Task) bool {
	if sess == nil || task == nil {
		return false
	}
	return task.CreatorID == sess.UserID || sess.IsAdmin()
}

// canViewTaskStats 任务统计/导出：助教/管理员/教师可看（spec §8.6：助教可看全站任务与统计）。
func canViewTaskStats(sess *auth.Session) bool {
	return isTaskStaff(sess)
}

// canViewTaskDetail 任务详情：创建者、管理角色或任务目标成员可看。
func canViewTaskDetail(sess *auth.Session, task *model.Task, isTarget bool) bool {
	if sess == nil || task == nil {
		return false
	}
	return task.CreatorID == sess.UserID || isTaskStaff(sess) || isTarget
}

// isOrgMemberActive 判断组织用户是否仍在读（v1 users.status NOT NULL，仅 active 计入）。
func isOrgMemberActive(status string) bool {
	return status == "active"
}

// ---------------------------------------------------------------- 缓存 key（spec §8.7）

// taskProgressCacheKey 个人进度缓存 key：必须包含 userId，避免把别人的状态发给本人（红线）。
func taskProgressCacheKey(taskID, userID int64) string {
	return "task:progress:v1:" + strconv.FormatInt(taskID, 10) + ":" + strconv.FormatInt(userID, 10)
}

// taskStatsCacheKey 聚合统计缓存 key：taskId + target（空 target 表示整任务汇总）。
func taskStatsCacheKey(taskID int64, targetType string, targetID int64) string {
	return "task:stats:v1:" + strconv.FormatInt(taskID, 10) + ":" + targetType + ":" + strconv.FormatInt(targetID, 10)
}

// taskStatsCacheKeysForTask 返回某任务可能出现的全部统计缓存 key（手动确认/归档后精确失效，不做 SCAN）。
func taskStatsCacheKeysForTask(taskID int64, targets []model.TaskTarget) []string {
	keys := []string{taskStatsCacheKey(taskID, "", 0)}
	for _, target := range targets {
		keys = append(keys, taskStatsCacheKey(taskID, target.TargetType, target.TargetID))
	}
	return keys
}
