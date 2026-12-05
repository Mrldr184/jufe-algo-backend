package service

// 二期任务判定引擎（spec §8.2 / §8.7）。
//
// 口径已定死（不得改动）：
//   - problem：user_solved_problems 存在 (user_id,platform,problem_key) 即完成（布置前 AC 也算，R7-A）；
//   - count：submit_logs 中 verdict='AC' 且 time∈[start_at,due_at) 的
//     COUNT(DISTINCT (platform,problem_key)) ≥ target_count（窗口不因过期延长）；
//   - manual：只看 task_item_checks；
//   - 人工确认优先于自动判定；撤销人工确认（删除 checks 行）后回到自动判定。
//
// 自动判定结果不落库（R20-A）：查询时惰性计算 + 60s 有限 TTL 缓存。
// 个人进度缓存 key 必须含 userId（否则会把别人的状态发给本人）；聚合统计 key 用 taskId+target。
// 两者都直接查表，不复用「个人周期统计」缓存，避免口径漂移。

import (
	"context"
	"fmt"

	data2 "jufe-algo/app/common/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// TaskItemProgress 单个 item 对某个用户的完成状态。
// Source：auto=自动判定命中；manual=人工确认（覆盖）；none=未完成。
type TaskItemProgress struct {
	ItemID int64  `json:"itemId"`
	Done   bool   `json:"done"`
	Source string `json:"source"`
}

// TaskProgress 单个用户在单个任务上的进度（Done=全部 item 完成）。
type TaskProgress struct {
	TotalItems int                `json:"totalItems"`
	DoneItems  int                `json:"doneItems"`
	Done       bool               `json:"done"`
	Items      []TaskItemProgress `json:"items"`
}

// computeTaskProgress 用已加载的判定数据计算单用户进度（纯函数：表驱动单测直接覆盖口径）。
//   - manual 是该用户已有人工确认的 itemID 集合（人工确认优先，TRUE 即完成）；
//   - solved 是 user_solved_problems 命中集合（problem 自动判定）；
//   - countAC 是任务窗口内 AC 去重题数（count 自动判定）。
func computeTaskProgress(items []model.TaskItem, manual map[int64]bool, solved map[dal.SolvedPair]struct{}, userID, countAC int64) *TaskProgress {
	progress := &TaskProgress{
		TotalItems: len(items),
		Items:      make([]TaskItemProgress, 0, len(items)),
	}
	for i := range items {
		item := &items[i]
		entry := TaskItemProgress{ItemID: int64(item.ID), Source: "none"}
		if manual[entry.ItemID] {
			entry.Done = true
			entry.Source = "manual"
		} else {
			switch item.ItemType {
			case model.TaskItemTypeProblem:
				if _, ok := solved[dal.SolvedPair{UserID: userID, Platform: item.Platform, ProblemKey: item.ProblemKey}]; ok {
					entry.Done = true
					entry.Source = "auto"
				}
			case model.TaskItemTypeCount:
				if item.TargetCount != nil && countAC >= int64(*item.TargetCount) {
					entry.Done = true
					entry.Source = "auto"
				}
			}
		}
		if entry.Done {
			progress.DoneItems++
		}
		progress.Items = append(progress.Items, entry)
	}
	progress.Done = progress.TotalItems > 0 && progress.DoneItems == progress.TotalItems
	return progress
}

// problemPairsOfItems 提取任务中所有指定题的 (platform, problem_key)，已去重。
func problemPairsOfItems(items []model.TaskItem) [][2]string {
	pairs := make([][2]string, 0, len(items))
	seen := make(map[[2]string]struct{}, len(items))
	for i := range items {
		item := &items[i]
		if item.ItemType != model.TaskItemTypeProblem {
			continue
		}
		pair := [2]string{item.Platform, item.ProblemKey}
		if _, ok := seen[pair]; ok {
			continue
		}
		seen[pair] = struct{}{}
		pairs = append(pairs, pair)
	}
	return pairs
}

// hasCountItems 任务是否包含刷题量 item（决定是否需要查 submit_logs 窗口）。
func hasCountItems(items []model.TaskItem) bool {
	for i := range items {
		if items[i].ItemType == model.TaskItemTypeCount {
			return true
		}
	}
	return false
}

// manualSetForUser 从人工确认记录中提取某用户「已确认」的 itemID 集合。
func manualSetForUser(checks []model.TaskItemCheck, userID int64) map[int64]bool {
	result := make(map[int64]bool)
	for i := range checks {
		if checks[i].UserID == userID {
			result[checks[i].ItemID] = true
		}
	}
	return result
}

// judgeOneUser 计算单个用户在某任务上的进度（直接查表，不走缓存）。
func (s *TaskService) judgeOneUser(ctx context.Context, task *model.Task, items []model.TaskItem, userID int64) (*TaskProgress, error) {
	checks, err := s.dal.ListChecksByTaskUsers(ctx, int64(task.ID), []int64{userID})
	if err != nil {
		return nil, err
	}
	manual := manualSetForUser(checks, userID)

	solved := map[dal.SolvedPair]struct{}{}
	if pairs := problemPairsOfItems(items); len(pairs) > 0 {
		solved, err = s.dal.ListSolvedPairs(ctx, []int64{userID}, pairs)
		if err != nil {
			return nil, err
		}
	}
	var countAC int64
	if hasCountItems(items) {
		counts, countErr := s.dal.CountWindowAC(ctx, []int64{userID}, task.StartAt, task.DueAt)
		if countErr != nil {
			return nil, countErr
		}
		countAC = counts[userID]
	}
	return computeTaskProgress(items, manual, solved, userID, countAC), nil
}

// judgeUsers 批量计算多个用户在同一任务上的进度（统计/快照用，避免逐用户 N+1）。
func (s *TaskService) judgeUsers(ctx context.Context, task *model.Task, items []model.TaskItem, userIDs []int64) (map[int64]*TaskProgress, error) {
	return s.judgeUsersWithDB(ctx, s.db, task, items, userIDs)
}

// judgeUsersTx 在事务内批量判定（归档快照必须在 tasks 行锁内构建，保证 checks 不漏）。
func (s *TaskService) judgeUsersTx(ctx context.Context, tx *gorm.DB, task *model.Task, items []model.TaskItem, userIDs []int64) (map[int64]*TaskProgress, error) {
	return s.judgeUsersWithDB(ctx, tx, task, items, userIDs)
}

// judgeUsersWithDB 是判定批量的共用实现：db 可以是事务句柄（归档）或默认连接（统计）。
func (s *TaskService) judgeUsersWithDB(ctx context.Context, db *gorm.DB, task *model.Task, items []model.TaskItem, userIDs []int64) (map[int64]*TaskProgress, error) {
	result := make(map[int64]*TaskProgress, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	checks, err := s.dal.ListChecksByTaskUsersTx(db, int64(task.ID), userIDs)
	if err != nil {
		return nil, err
	}
	solved := map[dal.SolvedPair]struct{}{}
	if pairs := problemPairsOfItems(items); len(pairs) > 0 {
		solved, err = s.dal.ListSolvedPairsTx(db, userIDs, pairs)
		if err != nil {
			return nil, err
		}
	}
	counts := map[int64]int64{}
	if hasCountItems(items) {
		counts, err = s.dal.CountWindowACTx(db, userIDs, task.StartAt, task.DueAt)
		if err != nil {
			return nil, err
		}
	}
	for _, userID := range userIDs {
		result[userID] = computeTaskProgress(items, manualSetForUser(checks, userID), solved, userID, counts[userID])
	}
	return result, nil
}

// judgeUserAcrossTasks 批量计算某用户在多个任务上的进度（「我收到的」列表 / 红点用）。
// 一次扫 checks / user_solved_problems，刷题量按不同任务窗口分别聚合，避免逐任务 N+1。
func (s *TaskService) judgeUserAcrossTasks(ctx context.Context, userID int64, tasks []*model.Task, itemsByTask map[int64][]model.TaskItem) (map[int64]*TaskProgress, error) {
	result := make(map[int64]*TaskProgress, len(tasks))
	if userID <= 0 || len(tasks) == 0 {
		return result, nil
	}
	taskIDs := make([]int64, 0, len(tasks))
	pairSet := make(map[[2]string]struct{})
	for _, task := range tasks {
		taskIDs = append(taskIDs, int64(task.ID))
		for _, pair := range problemPairsOfItems(itemsByTask[int64(task.ID)]) {
			pairSet[pair] = struct{}{}
		}
	}
	checks, err := s.dal.ListChecksByUserForTasks(ctx, userID, taskIDs)
	if err != nil {
		return nil, err
	}
	pairs := make([][2]string, 0, len(pairSet))
	for pair := range pairSet {
		pairs = append(pairs, pair)
	}
	solved := map[dal.SolvedPair]struct{}{}
	if len(pairs) > 0 {
		solved, err = s.dal.ListSolvedPairs(ctx, []int64{userID}, pairs)
		if err != nil {
			return nil, err
		}
	}
	countByWindow := make(map[[2]int64]int64)
	for _, task := range tasks {
		if !hasCountItems(itemsByTask[int64(task.ID)]) {
			continue
		}
		window := [2]int64{task.StartAt.Unix(), task.DueAt.Unix()}
		if _, ok := countByWindow[window]; ok {
			continue
		}
		counts, countErr := s.dal.CountWindowAC(ctx, []int64{userID}, task.StartAt, task.DueAt)
		if countErr != nil {
			return nil, countErr
		}
		countByWindow[window] = counts[userID]
	}
	for _, task := range tasks {
		taskID := int64(task.ID)
		progress := computeTaskProgress(itemsByTask[taskID], manualSetForUser(checks, userID), solved, userID, countByWindow[[2]int64{task.StartAt.Unix(), task.DueAt.Unix()}])
		result[taskID] = progress
	}
	return result, nil
}

// ---------------------------------------------------------------- 缓存（60s，手动确认后主动失效）

// cachedUserProgress 读取个人进度缓存（key 含 taskId+userId），未命中时惰性计算并回填。
func (s *TaskService) cachedUserProgress(ctx context.Context, task *model.Task, items []model.TaskItem, userID int64) (*TaskProgress, error) {
	if s.rdb == nil {
		// 无 Redis（单测/集成测试装配）直接回源，禁止 nil client 进入缓存原语。
		return s.judgeOneUser(ctx, task, items, userID)
	}
	key := taskProgressCacheKey(int64(task.ID), userID)
	progress, _, err := data2.GetCacheDalWithTTL[TaskProgress](ctx, s.rdb, key, taskCacheTTL, func(data *TaskProgress) error {
		computed, computeErr := s.judgeOneUser(ctx, task, items, userID)
		if computeErr != nil {
			return computeErr
		}
		*data = *computed
		return nil
	})
	if err != nil {
		return nil, err
	}
	if progress == nil {
		return nil, fmt.Errorf("task: 个人进度缓存回源结果为空")
	}
	return progress, nil
}

// invalidateProgressCache 手动确认后失效指定用户的个人进度缓存（精确删除，不做 SCAN）。
func (s *TaskService) invalidateProgressCache(ctx context.Context, taskID int64, userIDs ...int64) {
	if s.rdb == nil {
		return
	}
	keys := make([]string, 0, len(userIDs))
	for _, userID := range userIDs {
		if userID > 0 {
			keys = append(keys, taskProgressCacheKey(taskID, userID))
		}
	}
	if len(keys) == 0 {
		return
	}
	if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
		log.Warnf("task: 清理个人进度缓存失败 taskID=%d err=%v", taskID, err)
	}
}

// invalidateStatsCache 手动确认/归档后失效任务聚合统计缓存（整任务 + 每个 target，精确删除）。
func (s *TaskService) invalidateStatsCache(ctx context.Context, taskID int64, targets []model.TaskTarget) {
	if s.rdb == nil {
		return
	}
	keys := taskStatsCacheKeysForTask(taskID, targets)
	if len(keys) == 0 {
		return
	}
	if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
		log.Warnf("task: 清理统计缓存失败 taskID=%d err=%v", taskID, err)
	}
}
