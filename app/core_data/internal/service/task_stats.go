package service

// 二期任务统计 / CSV 导出 / 归档快照（spec §8.4 / §8.6）。
//
// 统计口径与完成判定完全一致：直接复用 task_judge.go 的判定结果，避免「页面一套、导出另一套」。
// 聚合统计 60s 缓存（key=taskId+target）；手动确认/归档后由 service 精确失效对应 key。

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	data2 "jufe-algo/app/common/data"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

// TaskStatsItem 单个任务项的完成人数。
type TaskStatsItem struct {
	ItemID    int64  `json:"itemId"`
	ItemType  string `json:"itemType"`
	Title     string `json:"title"`
	DoneCount int    `json:"doneCount"`
}

// TaskMissingItem 未完成项（未完成名单里「缺哪几项」）。
type TaskMissingItem struct {
	ItemID   int64  `json:"itemId"`
	ItemType string `json:"itemType"`
	Title    string `json:"title"`
}

// TaskUnfinishedMember 未完成成员（含缺项）。
type TaskUnfinishedMember struct {
	UserID       int64             `json:"userId"`
	Username     string            `json:"username"`
	Name         string            `json:"name"`
	Avatar       string            `json:"avatar"`
	StudentID7   string            `json:"studentId7"`
	DoneItems    int               `json:"doneItems"`
	TotalItems   int               `json:"totalItems"`
	MissingItems []TaskMissingItem `json:"missingItems"`
}

// TaskTargetStat 单个对象的完成对比。
type TaskTargetStat struct {
	TargetType     string  `json:"targetType"`
	TargetID       int64   `json:"targetId"`
	TargetName     string  `json:"targetName"`
	Members        int     `json:"members"`
	Completed      int     `json:"completed"`
	CompletionRate float64 `json:"completionRate"`
}

// TaskStatsData GET /v1/core/task/stats 的 data。
type TaskStatsData struct {
	TaskID           int64                  `json:"taskId"`
	Title            string                 `json:"title"`
	Status           string                 `json:"status"`
	StartAt          int64                  `json:"startAt"`
	DueAt            int64                  `json:"dueAt"`
	Expired          bool                   `json:"expired"`
	TotalMembers     int                    `json:"totalMembers"`
	CompletedMembers int                    `json:"completedMembers"`
	CompletionRate   float64                `json:"completionRate"`
	Items            []TaskStatsItem        `json:"items"`
	Unfinished       []TaskUnfinishedMember `json:"unfinished"`
	ByTarget         []TaskTargetStat       `json:"byTarget"`
	DataSyncedAt     int64                  `json:"dataSyncedAt"`
}

// TaskStatsReply GET /v1/core/task/stats 响应。
type TaskStatsReply struct {
	Code    int64         `json:"code"`
	Message string        `json:"message"`
	Data    TaskStatsData `json:"data"`
}

// TaskExportData 是 CSV 导出的内容（HTTP 层用 encoding/csv 流式写出，UTF-8 BOM）。
type TaskExportData struct {
	Filename string
	Header   []string
	Rows     [][]string
}

// Stats GET /v1/core/task/stats：完成率 / 未完成名单（缺哪几项）/ 每项完成人数 / 按对象对比。
// 权限：教师/助教/管理员（spec §8.6：助教可看全站任务与统计）。
func (s *TaskService) Stats(ctx context.Context, req *TaskStatsRequest) (*TaskStatsReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canViewTaskStats(sess) {
		return nil, kerrors.Forbidden("权限不足", "只有教师/助教/管理员可以查看任务统计")
	}
	if req == nil || req.TaskID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "taskId 不能为空")
	}
	task, err := s.dal.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.Stats.GetTask", err)
	}
	if task == nil {
		return nil, kerrors.NotFound("任务不存在", "任务不存在")
	}
	data, err := s.cachedTaskStats(ctx, task, req.TargetType, req.TargetID)
	if err != nil {
		return nil, taskMappedError("获取任务统计失败", "TaskService.Stats", err)
	}
	return &TaskStatsReply{Code: 0, Message: "获取任务统计成功", Data: *data}, nil
}

// cachedTaskStats 读取聚合统计缓存（key=taskId+target，60s TTL）。
func (s *TaskService) cachedTaskStats(ctx context.Context, task *model.Task, targetType string, targetID int64) (*TaskStatsData, error) {
	targetType, targetID, err := normalizeStatsTarget(targetType, targetID)
	if err != nil {
		return nil, err
	}
	if s.rdb == nil {
		return s.computeTaskStats(ctx, task, targetType, targetID)
	}
	key := taskStatsCacheKey(int64(task.ID), targetType, targetID)
	data, _, cacheErr := data2.GetCacheDalWithTTL[TaskStatsData](ctx, s.rdb, key, taskCacheTTL, func(cached *TaskStatsData) error {
		computed, computeErr := s.computeTaskStats(ctx, task, targetType, targetID)
		if computeErr != nil {
			return computeErr
		}
		*cached = *computed
		return nil
	})
	if cacheErr != nil {
		return nil, cacheErr
	}
	if data == nil {
		return nil, kerrors.InternalServer("统计失败", "统计缓存回源结果为空")
	}
	return data, nil
}

// normalizeStatsTarget 归一化统计筛选参数：要么都不传（整任务），要么同时给出。
func normalizeStatsTarget(targetType string, targetID int64) (string, int64, error) {
	targetType = strings.ToLower(strings.TrimSpace(targetType))
	if targetType == "" && targetID == 0 {
		return "", 0, nil
	}
	if targetType == "" || targetID <= 0 {
		return "", 0, kerrors.BadRequest("参数错误", "targetType/targetId 需同时提供")
	}
	switch targetType {
	case model.TaskTargetTypeClass, model.TaskTargetTypeTeam, model.TaskTargetTypeUser:
		return targetType, targetID, nil
	default:
		return "", 0, kerrors.BadRequest("参数错误", "targetType 仅支持 class/team/user")
	}
}

// taskScope 是一次统计/导出/快照需要的全部判定数据。
type taskScope struct {
	Task       *model.Task
	Items      []model.TaskItem
	Targets    []model.TaskTarget
	Membership *taskMembership
	Progress   map[int64]*TaskProgress
}

// loadTaskScope 加载任务统计所需数据并批量判定全部成员进度。
func (s *TaskService) loadTaskScope(ctx context.Context, task *model.Task) (*taskScope, error) {
	items, err := s.dal.ListItems(ctx, int64(task.ID))
	if err != nil {
		return nil, err
	}
	targets, err := s.dal.ListTargets(ctx, int64(task.ID))
	if err != nil {
		return nil, err
	}
	membership, err := s.resolveMembers(ctx, targets)
	if err != nil {
		return nil, err
	}
	userIDs := membership.memberIDs()
	progress, err := s.judgeUsers(ctx, task, items, userIDs)
	if err != nil {
		return nil, err
	}
	return &taskScope{Task: task, Items: items, Targets: targets, Membership: membership, Progress: progress}, nil
}

// scopeMemberIDs 返回筛选后的成员 ID（targetType 为空时返回全部成员）。
func (scope *taskScope) scopeMemberIDs(targetType string, targetID int64) ([]int64, error) {
	if targetType == "" {
		return scope.Membership.memberIDs(), nil
	}
	for _, target := range scope.Membership.Targets {
		if target.TargetType == targetType && target.TargetID == targetID {
			ids := make([]int64, len(target.MemberIDs))
			copy(ids, target.MemberIDs)
			return ids, nil
		}
	}
	return nil, kerrors.BadRequest("参数错误", "该对象不在任务布置对象中")
}

// computeTaskStats 计算统计（不带缓存）。
func (s *TaskService) computeTaskStats(ctx context.Context, task *model.Task, targetType string, targetID int64) (*TaskStatsData, error) {
	scope, err := s.loadTaskScope(ctx, task)
	if err != nil {
		return nil, err
	}
	memberIDs, err := scope.scopeMemberIDs(targetType, targetID)
	if err != nil {
		return nil, err
	}
	return s.buildTaskStats(ctx, task, scope, memberIDs), nil
}

// buildTaskStats 由已加载的 scope 组装统计数据。
func (s *TaskService) buildTaskStats(ctx context.Context, task *model.Task, scope *taskScope, memberIDs []int64) *TaskStatsData {
	data := &TaskStatsData{
		TaskID:       int64(task.ID),
		Title:        task.Title,
		Status:       task.Status,
		StartAt:      task.StartAt.Unix(),
		DueAt:        task.DueAt.Unix(),
		Expired:      task.IsExpired(time.Now()),
		Items:        make([]TaskStatsItem, 0, len(scope.Items)),
		Unfinished:   make([]TaskUnfinishedMember, 0),
		ByTarget:     buildTargetStats(scope.Membership, scope.Progress),
		DataSyncedAt: s.dataSyncedAt(ctx),
	}
	doneCountByItem := make(map[int64]int, len(scope.Items))
	completed := 0
	for _, userID := range memberIDs {
		progress := scope.Progress[userID]
		if progress == nil {
			continue
		}
		if progress.Done {
			completed++
		} else {
			data.Unfinished = append(data.Unfinished, unfinishedMemberOf(scope.Membership, scope.Items, progress, userID))
		}
		for _, entry := range progress.Items {
			if entry.Done {
				doneCountByItem[entry.ItemID]++
			}
		}
	}
	for i := range scope.Items {
		item := &scope.Items[i]
		data.Items = append(data.Items, TaskStatsItem{
			ItemID:    int64(item.ID),
			ItemType:  item.ItemType,
			Title:     taskItemDisplayTitle(item),
			DoneCount: doneCountByItem[int64(item.ID)],
		})
	}
	data.TotalMembers = len(memberIDs)
	data.CompletedMembers = completed
	data.CompletionRate = percentOf(completed, len(memberIDs))
	sort.Slice(data.Unfinished, func(i, j int) bool { return data.Unfinished[i].UserID < data.Unfinished[j].UserID })
	return data
}

// unfinishedMemberOf 组装单个未完成成员（含缺项列表）。
func unfinishedMemberOf(membership *taskMembership, items []model.TaskItem, progress *TaskProgress, userID int64) TaskUnfinishedMember {
	member := membership.ByUser[userID]
	entry := TaskUnfinishedMember{
		UserID:       userID,
		DoneItems:    progress.DoneItems,
		TotalItems:   progress.TotalItems,
		MissingItems: make([]TaskMissingItem, 0),
	}
	if member != nil {
		entry.Username = member.Username
		entry.Name = member.Name
		entry.Avatar = member.Avatar
		entry.StudentID7 = member.StudentID7
	}
	doneByItem := make(map[int64]bool, len(progress.Items))
	for _, itemProgress := range progress.Items {
		doneByItem[itemProgress.ItemID] = itemProgress.Done
	}
	for i := range items {
		item := &items[i]
		if doneByItem[int64(item.ID)] {
			continue
		}
		entry.MissingItems = append(entry.MissingItems, TaskMissingItem{
			ItemID:   int64(item.ID),
			ItemType: item.ItemType,
			Title:    taskItemDisplayTitle(item),
		})
	}
	return entry
}

// buildTargetStats 按对象分组对比（同一成员命中多个对象时分别计入，R8-B：进度按对象分开算）。
func buildTargetStats(membership *taskMembership, progress map[int64]*TaskProgress) []TaskTargetStat {
	if membership == nil {
		return []TaskTargetStat{}
	}
	list := make([]TaskTargetStat, 0, len(membership.Targets))
	for _, target := range membership.Targets {
		completed := 0
		for _, userID := range target.MemberIDs {
			if item, ok := progress[userID]; ok && item.Done {
				completed++
			}
		}
		list = append(list, TaskTargetStat{
			TargetType:     target.TargetType,
			TargetID:       target.TargetID,
			TargetName:     target.TargetName,
			Members:        len(target.MemberIDs),
			Completed:      completed,
			CompletionRate: percentOf(completed, len(target.MemberIDs)),
		})
	}
	return list
}

// percentOf 计算百分比（保留两位小数；分母为 0 时返回 0）。
func percentOf(numerator, denominator int) float64 {
	if denominator <= 0 {
		return 0
	}
	value := float64(numerator) * 100 / float64(denominator)
	return math.Round(value*100) / 100
}

// Export GET /v1/core/task/export：CSV 内容（UTF-8 BOM 由 HTTP 层写入；列名与 stats 同口径）。
// 行数 = 本任务对象成员总数（已完成名单 + 未完成名单可逐行复核，spec §17.1）。
func (s *TaskService) Export(ctx context.Context, req *TaskExportRequest) (*TaskExportData, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanExportClassData() {
		return nil, kerrors.Forbidden("权限不足", "只有教师/助教/管理员可以导出任务数据")
	}
	if req == nil || req.TaskID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "taskId 不能为空")
	}
	task, err := s.dal.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.Export.GetTask", err)
	}
	if task == nil {
		return nil, kerrors.NotFound("任务不存在", "任务不存在")
	}
	targetType, targetID, err := normalizeStatsTarget(req.TargetType, req.TargetID)
	if err != nil {
		return nil, err
	}
	scope, err := s.loadTaskScope(ctx, task)
	if err != nil {
		return nil, taskMappedError("获取任务数据失败", "TaskService.Export.LoadScope", err)
	}
	memberIDs, err := scope.scopeMemberIDs(targetType, targetID)
	if err != nil {
		return nil, err
	}
	export := &TaskExportData{
		Filename: "task-" + strconv.FormatInt(req.TaskID, 10) + ".csv",
		Header:   make([]string, 0, 7+len(scope.Items)),
		Rows:     make([][]string, 0, len(memberIDs)),
	}
	export.Header = append(export.Header, "学号", "姓名", "用户名", "完成状态", "完成项数", "总项数", "未完成项")
	for i := range scope.Items {
		export.Header = append(export.Header, safeCSVCell(taskItemDisplayTitle(&scope.Items[i])))
	}
	for _, userID := range memberIDs {
		progress := scope.Progress[userID]
		if progress == nil {
			continue
		}
		member := scope.Membership.ByUser[userID]
		row := make([]string, 0, len(export.Header))
		username, name, studentID := "", "", ""
		if member != nil {
			username, name, studentID = member.Username, member.Name, member.StudentID7
		}
		doneByItem := make(map[int64]bool, len(progress.Items))
		missing := make([]string, 0)
		for _, itemProgress := range progress.Items {
			doneByItem[itemProgress.ItemID] = itemProgress.Done
		}
		for i := range scope.Items {
			if !doneByItem[int64(scope.Items[i].ID)] {
				missing = append(missing, taskItemDisplayTitle(&scope.Items[i]))
			}
		}
		doneText := "未完成"
		if progress.Done {
			doneText = "已完成"
		}
		row = append(row, safeCSVCell(studentID), safeCSVCell(name), safeCSVCell(username), doneText,
			strconv.Itoa(progress.DoneItems), strconv.Itoa(progress.TotalItems), safeCSVCell(strings.Join(missing, "；")))
		for i := range scope.Items {
			if doneByItem[int64(scope.Items[i].ID)] {
				row = append(row, "是")
			} else {
				row = append(row, "否")
			}
		}
		export.Rows = append(export.Rows, row)
	}
	// 行序按学号/用户 ID 稳定排序（memberIDs 已按 userId 升序）。
	return export, nil
}

// safeCSVCell 防 CSV 公式注入：以 = + - @ 开头的文本加前导单引号（导出内容含用户可控标题）。
func safeCSVCell(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@':
		return "'" + value
	default:
		return value
	}
}

// ---------------------------------------------------------------- 归档快照

// taskSnapshotPayload 是 task_snapshots.payload 的结构（归档瞬间固化成员与完成结果）。
type taskSnapshotPayload struct {
	Version    int                  `json:"version"`
	ArchivedAt int64                `json:"archivedAt"`
	Task       taskSnapshotTask     `json:"task"`
	Items      []taskSnapshotItem   `json:"items"`
	Targets    []taskSnapshotTarget `json:"targets"`
	Members    []taskSnapshotMember `json:"members"`
	Summary    taskSnapshotSummary  `json:"summary"`
	ByTarget   []TaskTargetStat     `json:"byTarget"`
}

// taskSnapshotTask 快照里的任务主体（冻结归档时字段）。
type taskSnapshotTask struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	CreatorID   int64  `json:"creatorId"`
	CreatorName string `json:"creatorName"`
	CreatorRole int    `json:"creatorRole"`
	StartAt     int64  `json:"startAt"`
	DueAt       int64  `json:"dueAt"`
	CreatedAt   int64  `json:"createdAt"`
	ArchivedAt  int64  `json:"archivedAt"`
}

// taskSnapshotItem 快照里的任务项。
type taskSnapshotItem struct {
	ID          int64  `json:"id"`
	ItemType    string `json:"itemType"`
	Platform    string `json:"platform"`
	ProblemKey  string `json:"problemKey"`
	ProblemName string `json:"problemName"`
	ProblemURL  string `json:"problemUrl"`
	TargetCount int    `json:"targetCount"`
	ManualTitle string `json:"manualTitle"`
	ManualDesc  string `json:"manualDesc"`
	Title       string `json:"title"`
}

// taskSnapshotTarget 快照里的布置对象。
type taskSnapshotTarget struct {
	TargetType string `json:"targetType"`
	TargetID   int64  `json:"targetId"`
	TargetName string `json:"targetName"`
	Members    int    `json:"members"`
}

// taskSnapshotItemResult 快照里某成员某个 item 的完成结果。
type taskSnapshotItemResult struct {
	ItemID int64  `json:"itemId"`
	Done   bool   `json:"done"`
	Source string `json:"source"`
}

// taskSnapshotMember 快照里的成员完成记录（含学号，仅管理角色/本人可见）。
type taskSnapshotMember struct {
	UserID          int64                    `json:"userId"`
	Username        string                   `json:"username"`
	Name            string                   `json:"name"`
	StudentID7      string                   `json:"studentId7"`
	StudentID10     string                   `json:"studentId10"`
	ClassID         int64                    `json:"classId"`
	ElectiveClassID int64                    `json:"electiveClassId"`
	TargetRefs      []string                 `json:"targetRefs"`
	Done            bool                     `json:"done"`
	DoneItems       int                      `json:"doneItems"`
	TotalItems      int                      `json:"totalItems"`
	Items           []taskSnapshotItemResult `json:"items"`
}

// taskSnapshotSummary 快照汇总（不泄漏成员名单，可给本人看）。
type taskSnapshotSummary struct {
	TotalMembers     int             `json:"totalMembers"`
	CompletedMembers int             `json:"completedMembers"`
	CompletionRate   float64         `json:"completionRate"`
	Items            []TaskStatsItem `json:"items"`
}

// taskSnapshotMemberView 是普通成员查看归档任务时返回的裁剪快照（只看自己，不看他人学号）。
type taskSnapshotMemberView struct {
	Version    int                  `json:"version"`
	ArchivedAt int64                `json:"archivedAt"`
	Task       taskSnapshotTask     `json:"task"`
	Items      []taskSnapshotItem   `json:"items"`
	Targets    []taskSnapshotTarget `json:"targets"`
	Summary    taskSnapshotSummary  `json:"summary"`
	Member     *taskSnapshotMember  `json:"member"`
}

// buildSnapshotPayload 构建归档快照（成员为归档瞬间实时解析结果，写入后不再变化）。
func (s *TaskService) buildSnapshotPayload(ctx context.Context, task *model.Task, items []model.TaskItem, targets []model.TaskTarget, archivedAt time.Time) (*taskSnapshotPayload, error) {
	return s.buildSnapshotPayloadWithDB(ctx, s.db, task, items, targets, archivedAt)
}

// buildSnapshotPayloadTx 在事务内构建归档快照：与 tasks 行锁同一事务，
// 读到的人工确认/完成结果与随后提交的归档状态严格一致（P0 并发竞态修复）。
func (s *TaskService) buildSnapshotPayloadTx(ctx context.Context, tx *gorm.DB, task *model.Task, items []model.TaskItem, targets []model.TaskTarget, archivedAt time.Time) (*taskSnapshotPayload, error) {
	return s.buildSnapshotPayloadWithDB(ctx, tx, task, items, targets, archivedAt)
}

// buildSnapshotPayloadWithDB 是快照构建的共用实现：db 可以是事务句柄（归档）或默认连接（补写快照）。
func (s *TaskService) buildSnapshotPayloadWithDB(ctx context.Context, db *gorm.DB, task *model.Task, items []model.TaskItem, targets []model.TaskTarget, archivedAt time.Time) (*taskSnapshotPayload, error) {
	membership, err := s.resolveMembers(ctx, targets)
	if err != nil {
		return nil, err
	}
	userIDs := membership.memberIDs()
	progress, err := s.judgeUsersWithDB(ctx, db, task, items, userIDs)
	if err != nil {
		return nil, err
	}
	creatorName := ""
	if brief, briefErr := s.userBridge.GetUserBrief(ctx, task.CreatorID); briefErr != nil {
		return nil, briefErr
	} else if brief != nil {
		creatorName = brief.Name
	}
	payload := &taskSnapshotPayload{
		Version:    1,
		ArchivedAt: archivedAt.Unix(),
		Task: taskSnapshotTask{
			ID:          int64(task.ID),
			Title:       task.Title,
			Description: task.Description,
			CreatorID:   task.CreatorID,
			CreatorName: creatorName,
			CreatorRole: task.CreatorRole,
			StartAt:     task.StartAt.Unix(),
			DueAt:       task.DueAt.Unix(),
			CreatedAt:   task.CreatedAt.Unix(),
			ArchivedAt:  archivedAt.Unix(),
		},
		Items:    make([]taskSnapshotItem, 0, len(items)),
		Targets:  make([]taskSnapshotTarget, 0, len(membership.Targets)),
		Members:  make([]taskSnapshotMember, 0, len(membership.Members)),
		ByTarget: buildTargetStats(membership, progress),
		Summary:  taskSnapshotSummary{Items: make([]TaskStatsItem, 0, len(items))},
	}
	for i := range items {
		item := &items[i]
		snapshotItem := taskSnapshotItem{
			ID:          int64(item.ID),
			ItemType:    item.ItemType,
			Platform:    item.Platform,
			ProblemKey:  item.ProblemKey,
			ProblemName: item.ProblemName,
			ProblemURL:  item.ProblemURL,
			ManualTitle: item.ManualTitle,
			ManualDesc:  item.ManualDesc,
			Title:       taskItemDisplayTitle(item),
		}
		if item.TargetCount != nil {
			snapshotItem.TargetCount = *item.TargetCount
		}
		payload.Items = append(payload.Items, snapshotItem)
	}
	for _, target := range membership.Targets {
		payload.Targets = append(payload.Targets, taskSnapshotTarget{
			TargetType: target.TargetType,
			TargetID:   target.TargetID,
			TargetName: target.TargetName,
			Members:    len(target.MemberIDs),
		})
	}
	doneCountByItem := make(map[int64]int, len(items))
	completed := 0
	for _, member := range membership.Members {
		memberProgress := progress[member.UserID]
		if memberProgress == nil {
			continue
		}
		snapshotMember := taskSnapshotMember{
			UserID:          member.UserID,
			Username:        member.Username,
			Name:            member.Name,
			StudentID7:      member.StudentID7,
			StudentID10:     member.StudentID10,
			ClassID:         member.ClassID,
			ElectiveClassID: member.ElectiveClassID,
			TargetRefs:      member.TargetRefs,
			Done:            memberProgress.Done,
			DoneItems:       memberProgress.DoneItems,
			TotalItems:      memberProgress.TotalItems,
			Items:           make([]taskSnapshotItemResult, 0, len(memberProgress.Items)),
		}
		for _, itemProgress := range memberProgress.Items {
			snapshotMember.Items = append(snapshotMember.Items, taskSnapshotItemResult{
				ItemID: itemProgress.ItemID,
				Done:   itemProgress.Done,
				Source: itemProgress.Source,
			})
			if itemProgress.Done {
				doneCountByItem[itemProgress.ItemID]++
			}
		}
		if memberProgress.Done {
			completed++
		}
		payload.Members = append(payload.Members, snapshotMember)
	}
	for i := range items {
		item := &items[i]
		payload.Summary.Items = append(payload.Summary.Items, TaskStatsItem{
			ItemID:    int64(item.ID),
			ItemType:  item.ItemType,
			Title:     taskItemDisplayTitle(item),
			DoneCount: doneCountByItem[int64(item.ID)],
		})
	}
	payload.Summary.TotalMembers = len(membership.Members)
	payload.Summary.CompletedMembers = completed
	payload.Summary.CompletionRate = percentOf(completed, len(membership.Members))
	return payload, nil
}

// marshalTaskSnapshot 序列化快照 payload（JSONB）。
func marshalTaskSnapshot(payload *taskSnapshotPayload) (string, error) {
	if payload == nil {
		return "", kerrors.InternalServer("归档失败", "归档快照为空")
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// parseTaskSnapshot 反序列化快照 payload。
func parseTaskSnapshot(raw string) (*taskSnapshotPayload, error) {
	payload := &taskSnapshotPayload{}
	if err := json.Unmarshal([]byte(raw), payload); err != nil {
		return nil, err
	}
	return payload, nil
}
