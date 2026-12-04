package service

// 班级/团队「任务完成情况」汇总（B7，spec §10.4 班级详情里的任务区块）。
//
//	GET /v1/core/task/target-summary?targetType=class|team&targetId=&status=active
//
// 背景：班级详情原设计调 task/list?targetType=class&targetId=，但 task/list 只返回「我收到的/我布置的」，
// 学生看不到全班任务。本接口按对象返回该班级/团队上的全部任务与完成计数（不含成员明细）：
//   - 目标成员实时解析（contracts.OrgBridge，只算 status=active，与 B3 口径一致）；
//   - 完成判定复用 B3 判定引擎 judgeUsers 批量计算（problem/count/manual + 人工覆盖优先），不逐用户请求；
//   - 只返回 taskId/title/startAt/dueAt/status/itemCount/totalMembers/doneMembers/completionRate；
//   - 缓存 60s（key 含 targetType/targetId/status）；手动确认/归档后精确失效对应对象的 key（不做 SCAN）；
//   - 登录态可读（学生也能看本班任务完成情况，R17 班级页可见）；对象不存在 404。

import (
	"context"
	"strconv"
	"strings"

	data2 "cwxu-algo/app/common/data"
	"cwxu-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

const (
	// taskTargetSummaryCacheVersion 缓存 key 版本（口径变化时升级，旧 key 自然过期）。
	taskTargetSummaryCacheVersion = "v1"
)

// TaskTargetSummaryRequest GET /v1/core/task/target-summary 查询参数。
type TaskTargetSummaryRequest struct {
	TargetType string `json:"targetType" form:"targetType"`
	TargetID   int64  `json:"targetId" form:"targetId"`
	Status     string `json:"status" form:"status"`
}

// TaskTargetSummaryRow 单个任务在该对象上的完成汇总（只给计数，不给成员明细）。
type TaskTargetSummaryRow struct {
	TaskID         int64   `json:"taskId"`
	Title          string  `json:"title"`
	StartAt        int64   `json:"startAt"`
	DueAt          int64   `json:"dueAt"`
	Status         string  `json:"status"`
	ItemCount      int     `json:"itemCount"`
	TotalMembers   int     `json:"totalMembers"`
	DoneMembers    int     `json:"doneMembers"`
	CompletionRate float64 `json:"completionRate"`
}

// TaskTargetSummaryData 对象任务汇总数据。
type TaskTargetSummaryData struct {
	TargetType string                 `json:"targetType"`
	TargetID   int64                  `json:"targetId"`
	TargetName string                 `json:"targetName"`
	Total      int64                  `json:"total"`
	List       []TaskTargetSummaryRow `json:"list"`
}

// TaskTargetSummaryReply GET /v1/core/task/target-summary 响应。
type TaskTargetSummaryReply struct {
	Code    int64                 `json:"code"`
	Message string                `json:"message"`
	Data    TaskTargetSummaryData `json:"data"`
}

// TargetSummary GET /v1/core/task/target-summary：按班级/团队汇总任务完成情况（登录可读，60s 缓存）。
func (s *TaskService) TargetSummary(ctx context.Context, req *TaskTargetSummaryRequest) (*TaskTargetSummaryReply, error) {
	if _, err := requireTaskSession(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求参数不能为空")
	}
	targetType, targetID, err := normalizeTargetSummaryTarget(req.TargetType, req.TargetID)
	if err != nil {
		return nil, err
	}
	statuses, err := normalizeTaskStatusFilter(req.Status, taskStatusFilterActive)
	if err != nil {
		return nil, err
	}
	if s.userBridge == nil {
		return nil, kerrors.InternalServer("获取任务完成情况失败", "组织服务暂不可用，请稍后重试")
	}
	targetName, err := s.targetSummaryObjectName(ctx, targetType, targetID)
	if err != nil {
		return nil, err
	}
	data, err := s.cachedTargetSummary(ctx, targetType, targetID, targetName, statuses)
	if err != nil {
		return nil, taskMappedError("获取任务完成情况失败", "TaskService.TargetSummary", err)
	}
	if data == nil {
		return nil, kerrors.InternalServer("获取任务完成情况失败", "汇总结果为空")
	}
	return &TaskTargetSummaryReply{Code: 0, Message: "获取任务完成情况成功", Data: *data}, nil
}

// normalizeTargetSummaryTarget 归一化对象参数：只支持 class/team，ID 必须为正。
func normalizeTargetSummaryTarget(rawType string, targetID int64) (string, int64, error) {
	targetType := strings.ToLower(strings.TrimSpace(rawType))
	switch targetType {
	case model.TaskTargetTypeClass, model.TaskTargetTypeTeam:
	default:
		return "", 0, kerrors.BadRequest("参数错误", "targetType 仅支持 class/team")
	}
	if targetID <= 0 {
		return "", 0, kerrors.BadRequest("参数错误", "targetId 不能为空")
	}
	return targetType, targetID, nil
}

// targetSummaryObjectName 校验对象存在并返回展示名；不存在返回 404。
// 已归档班级/已解散团队仍视为存在（历史任务可查），成员按当前实时解析（可能为 0）。
func (s *TaskService) targetSummaryObjectName(ctx context.Context, targetType string, targetID int64) (string, error) {
	switch targetType {
	case model.TaskTargetTypeClass:
		brief, err := s.userBridge.GetClassBrief(ctx, targetID)
		if err != nil {
			return "", taskMappedError("获取班级信息失败", "TaskService.TargetSummary.GetClassBrief", err)
		}
		if brief == nil {
			return "", kerrors.NotFound("班级不存在", "班级不存在")
		}
		return brief.Name, nil
	case model.TaskTargetTypeTeam:
		brief, err := s.userBridge.GetTeamBrief(ctx, targetID)
		if err != nil {
			return "", taskMappedError("获取团队信息失败", "TaskService.TargetSummary.GetTeamBrief", err)
		}
		if brief == nil {
			return "", kerrors.NotFound("团队不存在", "团队不存在")
		}
		return brief.Name, nil
	default:
		return "", kerrors.BadRequest("参数错误", "targetType 仅支持 class/team")
	}
}

// cachedTargetSummary 读取/回源对象任务汇总缓存（60s；rdb 为空时直接计算，便于单测/降级）。
func (s *TaskService) cachedTargetSummary(
	ctx context.Context,
	targetType string,
	targetID int64,
	targetName string,
	statuses []string,
) (*TaskTargetSummaryData, error) {
	compute := func() (*TaskTargetSummaryData, error) {
		return s.computeTargetSummary(ctx, targetType, targetID, targetName, statuses)
	}
	if s.rdb == nil {
		return compute()
	}
	key := taskTargetSummaryCacheKey(targetType, targetID, taskTargetSummaryStatusKey(statuses))
	data, _, err := data2.GetCacheDalWithTTL[TaskTargetSummaryData](ctx, s.rdb, key, taskCacheTTL, func(cached *TaskTargetSummaryData) error {
		computed, computeErr := compute()
		if computeErr != nil {
			return computeErr
		}
		*cached = *computed
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

// computeTargetSummary 计算对象任务汇总（缓存回源；不逐用户查询：每个任务一次批量判定）。
func (s *TaskService) computeTargetSummary(
	ctx context.Context,
	targetType string,
	targetID int64,
	targetName string,
	statuses []string,
) (*TaskTargetSummaryData, error) {
	tasks, err := s.dal.ListTasksByTarget(ctx, targetType, targetID, statuses)
	if err != nil {
		return nil, err
	}
	data := &TaskTargetSummaryData{
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Total:      int64(len(tasks)),
		List:       make([]TaskTargetSummaryRow, 0, len(tasks)),
	}
	if len(tasks) == 0 {
		return data, nil
	}

	taskIDs := make([]int64, 0, len(tasks))
	for i := range tasks {
		taskIDs = append(taskIDs, int64(tasks[i].ID))
	}
	itemRows, err := s.dal.ListItemsByTaskIDs(ctx, taskIDs)
	if err != nil {
		return nil, err
	}
	itemsByTask := groupTaskItems(itemRows)

	// 目标成员实时解析（只取本对象；离校/禁用不计，与 B3 任务口径一致）。
	membership, err := s.resolveMembers(ctx, []model.TaskTarget{{TargetType: targetType, TargetID: targetID}})
	if err != nil {
		return nil, err
	}
	memberIDs := membership.memberIDs()
	totalMembers := len(memberIDs)
	doneByTask := make(map[int64]int)

	// 逐任务批量判定（judgeUsers 一次查 checks/solved/count，成员维度不发 N+1 请求）。
	for i := range tasks {
		task := &tasks[i]
		items := itemsByTask[int64(task.ID)]
		progress, judgeErr := s.judgeUsers(ctx, task, items, memberIDs)
		if judgeErr != nil {
			return nil, judgeErr
		}
		done := 0
		for _, userID := range memberIDs {
			if entry, ok := progress[userID]; ok && entry.Done {
				done++
			}
		}
		doneByTask[int64(task.ID)] = done
		data.List = append(data.List, TaskTargetSummaryRow{
			TaskID:         int64(task.ID),
			Title:          task.Title,
			StartAt:        task.StartAt.Unix(),
			DueAt:          task.DueAt.Unix(),
			Status:         task.Status,
			ItemCount:      len(items),
			TotalMembers:   totalMembers,
			DoneMembers:    done,
			CompletionRate: percentOf(done, totalMembers),
		})
	}
	return data, nil
}

// ---------------------------------------------------------------- 缓存 key / 精确失效（spec §8.7 红线）

// taskTargetSummaryStatusKey 把状态集合收敛为缓存 key 片段：active/archived/all。
func taskTargetSummaryStatusKey(statuses []string) string {
	active, archived := false, false
	for _, status := range statuses {
		switch status {
		case model.TaskStatusActive:
			active = true
		case model.TaskStatusArchived:
			archived = true
		}
	}
	switch {
	case active && archived:
		return "all"
	case archived:
		return "archived"
	default:
		return "active"
	}
}

// taskTargetSummaryCacheKey 对象任务汇总缓存 key（60s TTL）。
func taskTargetSummaryCacheKey(targetType string, targetID int64, statusKey string) string {
	return "task:target-summary:" + taskTargetSummaryCacheVersion + ":" + targetType + ":" +
		strconv.FormatInt(targetID, 10) + ":" + statusKey
}

// taskTargetSummaryCacheKeysForTargets 返回任务各 class/team 对象在三种状态过滤下的全部 key
// （手动确认/归档后精确删除，不做 SCAN）。
func taskTargetSummaryCacheKeysForTargets(targets []model.TaskTarget) []string {
	statusKeys := []string{"active", "archived", "all"}
	seen := make(map[string]struct{}, len(targets)*len(statusKeys))
	keys := make([]string, 0, len(targets)*len(statusKeys))
	for _, target := range targets {
		if target.TargetType != model.TaskTargetTypeClass && target.TargetType != model.TaskTargetTypeTeam {
			continue
		}
		for _, statusKey := range statusKeys {
			key := taskTargetSummaryCacheKey(target.TargetType, target.TargetID, statusKey)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	return keys
}

// invalidateTargetSummaryCache 手动确认/归档/修改后精确失效相关对象的任务汇总缓存。
func (s *TaskService) invalidateTargetSummaryCache(ctx context.Context, targets []model.TaskTarget) {
	if s.rdb == nil {
		return
	}
	keys := taskTargetSummaryCacheKeysForTargets(targets)
	if len(keys) == 0 {
		return
	}
	if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
		log.Errorf("task: 清理对象任务汇总缓存失败 keys=%d err=%v", len(keys), err)
	}
}
