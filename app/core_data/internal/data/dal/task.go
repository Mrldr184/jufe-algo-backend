package dal

// 二期任务系统数据访问层（spec §8 / 迁移 0009）。
//
// 任务主体（tasks / task_items / task_targets）与人工确认（task_item_checks）在本模块；
// 自动判定数据来自 core_data 自己的 submit_logs / user_solved_problems。
// 跨模块的班级/团队目标成员解析一律走 contracts.OrgBridge（见 service 层），本文件不 JOIN user 模块的表。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TaskDal 任务系统数据访问。
type TaskDal struct {
	db *gorm.DB
}

// NewTaskDal 构造任务 DAL。
func NewTaskDal(d *data.Data) *TaskDal {
	return &TaskDal{db: d.DB}
}

// usableTx 返回事务句柄（nil 时回退默认连接）。
func usableTx(tx *gorm.DB, db *gorm.DB) *gorm.DB {
	if tx != nil {
		return tx
	}
	return db
}

// lockForUpdate 构造 SELECT ... FOR UPDATE 子句。
// 归档/修改/人工确认都先锁 tasks 行：保证「快照构建 → 状态更新 → 写 checks」串行化，
// 不会出现人工确认落在快照构建与归档提交之间而丢失（P0 并发竞态修复）。
func lockForUpdate() clause.Expression {
	return clause.Locking{Strength: "UPDATE"}
}

// placeholders 生成 "?,?,?" 形式的占位符串（参数个数由调用方控制，禁止拼接用户输入）。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ---------------------------------------------------------------- tasks

// CreateTaskTx 在事务内创建任务主体 + items + targets；成功后回填 task.ID。
func (d *TaskDal) CreateTaskTx(ctx context.Context, tx *gorm.DB, task *model.Task, items []model.TaskItem, targets []model.TaskTarget) error {
	if tx == nil {
		return fmt.Errorf("task dal: CreateTaskTx 需要事务")
	}
	if task == nil {
		return fmt.Errorf("task dal: task 不能为 nil")
	}
	if err := tx.WithContext(ctx).Create(task).Error; err != nil {
		return err
	}
	taskID := int64(task.ID)
	for i := range items {
		items[i].TaskID = taskID
		items[i].Sort = i
	}
	if len(items) > 0 {
		if err := tx.WithContext(ctx).Create(&items).Error; err != nil {
			return err
		}
	}
	for i := range targets {
		targets[i].TaskID = taskID
	}
	if len(targets) > 0 {
		if err := tx.WithContext(ctx).Create(&targets).Error; err != nil {
			return err
		}
	}
	return nil
}

// GetTask 按 ID 读取任务；不存在返回 (nil, nil)。
func (d *TaskDal) GetTask(ctx context.Context, taskID int64) (*model.Task, error) {
	return d.getTask(d.db.WithContext(ctx), taskID)
}

func (d *TaskDal) getTask(db *gorm.DB, taskID int64) (*model.Task, error) {
	if taskID <= 0 {
		return nil, nil
	}
	var task model.Task
	err := db.Where("id = ?", taskID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// GetTaskForUpdate 在事务内对 tasks 行加行锁并读取（不存在返回 (nil, nil)）。
// 归档/修改/人工确认的唯一锁入口：锁内重读 items/targets/checks 并完成写入，
// 保证人工确认不会落在快照构建与归档提交之间（P0 并发竞态修复）。
func (d *TaskDal) GetTaskForUpdate(ctx context.Context, tx *gorm.DB, taskID int64) (*model.Task, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: GetTaskForUpdate 需要事务")
	}
	if taskID <= 0 {
		return nil, nil
	}
	var task model.Task
	err := tx.WithContext(ctx).Clauses(lockForUpdate()).Where("id = ?", taskID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// ArchiveTaskTx 把 active 任务置为 archived；返回实际更新行数（0 表示已归档或不存在）。
func (d *TaskDal) ArchiveTaskTx(tx *gorm.DB, taskID, archivedBy int64, at time.Time) (int64, error) {
	if tx == nil {
		return 0, fmt.Errorf("task dal: ArchiveTaskTx 需要事务")
	}
	result := tx.Model(&model.Task{}).
		Where("id = ? AND status = ?", taskID, model.TaskStatusActive).
		Updates(map[string]any{
			"status":      model.TaskStatusArchived,
			"archived_by": archivedBy,
			"archived_at": at,
			"updated_at":  at,
		})
	return result.RowsAffected, result.Error
}

// CreateSnapshotTx 写入归档快照（每个任务一份，重复归档幂等跳过）。
func (d *TaskDal) CreateSnapshotTx(tx *gorm.DB, taskID int64, payload string) error {
	if tx == nil {
		return fmt.Errorf("task dal: CreateSnapshotTx 需要事务")
	}
	return usableTx(tx, d.db).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "task_id"}}, DoNothing: true}).
		Create(&model.TaskSnapshot{TaskID: taskID, Payload: payload, CreatedAt: time.Now()}).Error
}

// GetSnapshot 读取归档快照；不存在返回 (nil, nil)。
func (d *TaskDal) GetSnapshot(ctx context.Context, taskID int64) (*model.TaskSnapshot, error) {
	return d.getSnapshot(d.db.WithContext(ctx), taskID)
}

// GetSnapshotTx 事务内读取归档快照（归档/补写快照的幂等分支用）。
func (d *TaskDal) GetSnapshotTx(tx *gorm.DB, taskID int64) (*model.TaskSnapshot, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: GetSnapshotTx 需要事务")
	}
	return d.getSnapshot(tx, taskID)
}

func (d *TaskDal) getSnapshot(db *gorm.DB, taskID int64) (*model.TaskSnapshot, error) {
	if taskID <= 0 {
		return nil, nil
	}
	var snapshot model.TaskSnapshot
	err := db.Where("task_id = ?", taskID).First(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// ListCreatedTasks 分页查询「我布置的」任务。
func (d *TaskDal) ListCreatedTasks(ctx context.Context, creatorID int64, statuses []string, page, pageSize int64) ([]model.Task, int64, error) {
	page, pageSize = normalizeTaskPage(page, pageSize)
	base := d.db.WithContext(ctx).Model(&model.Task{}).Where("creator_id = ?", creatorID)
	if len(statuses) > 0 {
		base = base.Where("status IN ?", statuses)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.Task, 0)
	err := base.Order("created_at DESC, id DESC").
		Limit(int(pageSize)).Offset(int((page - 1) * pageSize)).
		Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListMemberTasks 分页查询「我收到的」active 任务：目标命中我的个人/行政班/选班班/团队，且非本人创建。
func (d *TaskDal) ListMemberTasks(ctx context.Context, userID, classID, electiveClassID, teamID int64, page, pageSize int64) ([]model.Task, int64, error) {
	page, pageSize = normalizeTaskPage(page, pageSize)
	where, args := memberTaskTargetCondition(userID, classID, electiveClassID, teamID)
	if where == "" {
		return []model.Task{}, 0, nil
	}
	base := d.db.WithContext(ctx).Model(&model.Task{}).
		Where("status = ?", model.TaskStatusActive).
		Where("creator_id <> ?", userID).
		Where(where, args...)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.Task, 0)
	err := base.Order("created_at DESC, id DESC").
		Limit(int(pageSize)).Offset(int((page - 1) * pageSize)).
		Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListAllMemberTasks 查询「我收到的」全部 active 任务（红点用，最多 limit 条防止恶意堆积）。
func (d *TaskDal) ListAllMemberTasks(ctx context.Context, userID, classID, electiveClassID, teamID int64, limit int) ([]model.Task, error) {
	where, args := memberTaskTargetCondition(userID, classID, electiveClassID, teamID)
	if where == "" {
		return []model.Task{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows := make([]model.Task, 0)
	err := d.db.WithContext(ctx).Model(&model.Task{}).
		Where("status = ?", model.TaskStatusActive).
		Where("creator_id <> ?", userID).
		Where(where, args...).
		Order("created_at DESC, id DESC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// memberTaskTargetCondition 构造「目标命中我」的 EXISTS 子查询条件。
func memberTaskTargetCondition(userID, classID, electiveClassID, teamID int64) (string, []any) {
	conds := make([]string, 0, 4)
	args := make([]any, 0, 4)
	if userID > 0 {
		conds = append(conds, "(tt.target_type = 'user' AND tt.target_id = ?)")
		args = append(args, userID)
	}
	if classID > 0 {
		conds = append(conds, "(tt.target_type = 'class' AND tt.target_id = ?)")
		args = append(args, classID)
	}
	if electiveClassID > 0 {
		conds = append(conds, "(tt.target_type = 'class' AND tt.target_id = ?)")
		args = append(args, electiveClassID)
	}
	if teamID > 0 {
		conds = append(conds, "(tt.target_type = 'team' AND tt.target_id = ?)")
		args = append(args, teamID)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return "EXISTS (SELECT 1 FROM task_targets AS tt WHERE tt.task_id = tasks.id AND (" +
		strings.Join(conds, " OR ") + "))", args
}

// ListAdminTasks 后台全站任务列表（管理员）。
func (d *TaskDal) ListAdminTasks(ctx context.Context, statuses []string, keyword string, page, pageSize int64) ([]model.Task, int64, error) {
	page, pageSize = normalizeTaskPage(page, pageSize)
	base := d.db.WithContext(ctx).Model(&model.Task{})
	if len(statuses) > 0 {
		base = base.Where("status IN ?", statuses)
	}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		base = base.Where("title ILIKE ?", "%"+keyword+"%")
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.Task, 0)
	err := base.Order("created_at DESC, id DESC").
		Limit(int(pageSize)).Offset(int((page - 1) * pageSize)).
		Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListTasksByTarget 返回布置到指定对象（class/team）的任务；statuses 为 active/archived 过滤。
// 供「班级详情·任务完成情况」按对象汇总（task_targets 唯一约束保证一任务一对象最多一行）。
func (d *TaskDal) ListTasksByTarget(ctx context.Context, targetType string, targetID int64, statuses []string) ([]model.Task, error) {
	tasks := make([]model.Task, 0)
	query := d.db.WithContext(ctx).
		Model(&model.Task{}).
		Joins("JOIN task_targets ON task_targets.task_id = tasks.id").
		Where("task_targets.target_type = ? AND task_targets.target_id = ?", targetType, targetID)
	if len(statuses) > 0 {
		query = query.Where("tasks.status IN ?", statuses)
	}
	if err := query.Order("tasks.due_at DESC, tasks.id DESC").Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

func normalizeTaskPage(page, pageSize int64) (int64, int64) {
	if page < 1 {
		page = 1
	}
	if page > 100000 {
		page = 100000
	}
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}
	return page, pageSize
}

// ---------------------------------------------------------------- task_items / task_targets

// ListItems 读取任务全部 item（按 sort,id 升序）。
func (d *TaskDal) ListItems(ctx context.Context, taskID int64) ([]model.TaskItem, error) {
	return d.listItems(d.db.WithContext(ctx), taskID)
}

// ListItemsTx 事务内读取任务全部 item（归档/修改在任务行锁内重读，避免读到旧状态）。
func (d *TaskDal) ListItemsTx(tx *gorm.DB, taskID int64) ([]model.TaskItem, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: ListItemsTx 需要事务")
	}
	return d.listItems(tx, taskID)
}

func (d *TaskDal) listItems(db *gorm.DB, taskID int64) ([]model.TaskItem, error) {
	rows := make([]model.TaskItem, 0)
	err := db.Where("task_id = ?", taskID).Order("sort ASC, id ASC").Find(&rows).Error
	return rows, err
}

// ListItemsByTaskIDs 批量读取多个任务的 item（列表/红点批量判定用）。
func (d *TaskDal) ListItemsByTaskIDs(ctx context.Context, taskIDs []int64) ([]model.TaskItem, error) {
	rows := make([]model.TaskItem, 0)
	if len(taskIDs) == 0 {
		return rows, nil
	}
	err := d.db.WithContext(ctx).Where("task_id IN ?", taskIDs).Order("task_id ASC, sort ASC, id ASC").Find(&rows).Error
	return rows, err
}

// ListTargets 读取任务全部对象。
func (d *TaskDal) ListTargets(ctx context.Context, taskID int64) ([]model.TaskTarget, error) {
	return d.listTargets(d.db.WithContext(ctx), taskID)
}

// ListTargetsTx 事务内读取任务全部对象（任务行锁内重读）。
func (d *TaskDal) ListTargetsTx(tx *gorm.DB, taskID int64) ([]model.TaskTarget, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: ListTargetsTx 需要事务")
	}
	return d.listTargets(tx, taskID)
}

func (d *TaskDal) listTargets(db *gorm.DB, taskID int64) ([]model.TaskTarget, error) {
	rows := make([]model.TaskTarget, 0)
	err := db.Where("task_id = ?", taskID).Order("id ASC").Find(&rows).Error
	return rows, err
}

// ListTargetsByTaskIDs 批量读取多个任务的对象。
func (d *TaskDal) ListTargetsByTaskIDs(ctx context.Context, taskIDs []int64) ([]model.TaskTarget, error) {
	rows := make([]model.TaskTarget, 0)
	if len(taskIDs) == 0 {
		return rows, nil
	}
	err := d.db.WithContext(ctx).Where("task_id IN ?", taskIDs).Order("task_id ASC, id ASC").Find(&rows).Error
	return rows, err
}

// ---------------------------------------------------------------- task_item_checks

// ListChecksByTaskUsers 读取任务内指定用户集合的人工确认记录。
func (d *TaskDal) ListChecksByTaskUsers(ctx context.Context, taskID int64, userIDs []int64) ([]model.TaskItemCheck, error) {
	return d.listChecksByTaskUsers(d.db.WithContext(ctx), taskID, userIDs)
}

// ListChecksByTaskUsersTx 事务内读取人工确认记录（归档快照在任务行锁内读取，保证不漏确认）。
func (d *TaskDal) ListChecksByTaskUsersTx(tx *gorm.DB, taskID int64, userIDs []int64) ([]model.TaskItemCheck, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: ListChecksByTaskUsersTx 需要事务")
	}
	return d.listChecksByTaskUsers(tx, taskID, userIDs)
}

func (d *TaskDal) listChecksByTaskUsers(db *gorm.DB, taskID int64, userIDs []int64) ([]model.TaskItemCheck, error) {
	rows := make([]model.TaskItemCheck, 0)
	if taskID <= 0 || len(userIDs) == 0 {
		return rows, nil
	}
	err := db.Where("task_id = ? AND user_id IN ?", taskID, userIDs).Find(&rows).Error
	return rows, err
}

// ListChecksByUserForTasks 读取某用户在一批任务内的人工确认记录（红点/我收到的列表用）。
func (d *TaskDal) ListChecksByUserForTasks(ctx context.Context, userID int64, taskIDs []int64) ([]model.TaskItemCheck, error) {
	rows := make([]model.TaskItemCheck, 0)
	if userID <= 0 || len(taskIDs) == 0 {
		return rows, nil
	}
	err := d.db.WithContext(ctx).
		Where("user_id = ? AND task_id IN ?", userID, taskIDs).
		Find(&rows).Error
	return rows, err
}

// UpsertCheckTx 在事务内写入/更新人工确认（同一 item+user 只保留一行，人工确认优先于自动判定）。
// 必须与 tasks 行锁同一事务提交：防止人工确认落在归档快照构建与归档提交之间而丢失。
func (d *TaskDal) UpsertCheckTx(tx *gorm.DB, check *model.TaskItemCheck) error {
	if tx == nil {
		return fmt.Errorf("task dal: UpsertCheckTx 需要事务")
	}
	if check == nil {
		return fmt.Errorf("task dal: check 不能为 nil")
	}
	if check.CheckedAt.IsZero() {
		check.CheckedAt = time.Now()
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "item_id"}, {Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"task_id", "checked_by", "note", "checked_at"}),
	}).Create(check).Error
}

// DeleteCheckTx 在事务内撤销人工确认；返回删除行数（0 表示本来就没有确认记录）。
func (d *TaskDal) DeleteCheckTx(tx *gorm.DB, itemID, userID int64) (int64, error) {
	if tx == nil {
		return 0, fmt.Errorf("task dal: DeleteCheckTx 需要事务")
	}
	result := tx.Where("item_id = ? AND user_id = ?", itemID, userID).
		Delete(&model.TaskItemCheck{})
	return result.RowsAffected, result.Error
}

// ---------------------------------------------------------------- 自动判定查询

// SolvedPair 是一条 user_solved_problems 命中记录（用户 + 平台 + 题目键）。
type SolvedPair struct {
	UserID     int64
	Platform   string
	ProblemKey string
}

// ListSolvedPairs 批量查询「指定题」完成情况：命中 (user, platform, problem_key) 即完成。
// 直接查 user_solved_problems（不复用个人周期统计缓存，避免口径漂移，spec §8.2）。
func (d *TaskDal) ListSolvedPairs(ctx context.Context, userIDs []int64, pairs [][2]string) (map[SolvedPair]struct{}, error) {
	return d.listSolvedPairs(d.db.WithContext(ctx), userIDs, pairs)
}

// ListSolvedPairsTx 事务内查询指定题完成情况（归档快照在任务行锁内构建）。
func (d *TaskDal) ListSolvedPairsTx(tx *gorm.DB, userIDs []int64, pairs [][2]string) (map[SolvedPair]struct{}, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: ListSolvedPairsTx 需要事务")
	}
	return d.listSolvedPairs(tx, userIDs, pairs)
}

func (d *TaskDal) listSolvedPairs(db *gorm.DB, userIDs []int64, pairs [][2]string) (map[SolvedPair]struct{}, error) {
	result := make(map[SolvedPair]struct{})
	if len(userIDs) == 0 || len(pairs) == 0 {
		return result, nil
	}
	pairPlaceholders := strings.TrimSuffix(strings.Repeat("(?,?),", len(pairs)), ",")
	sql := fmt.Sprintf(
		"SELECT user_id, platform, problem_key FROM user_solved_problems WHERE user_id IN (%s) AND (platform, problem_key) IN (%s)",
		placeholders(len(userIDs)), pairPlaceholders,
	)
	args := make([]any, 0, len(userIDs)+2*len(pairs))
	for _, id := range userIDs {
		args = append(args, id)
	}
	for _, pair := range pairs {
		args = append(args, pair[0], pair[1])
	}
	var rows []struct {
		UserID     int64  `gorm:"column:user_id"`
		Platform   string `gorm:"column:platform"`
		ProblemKey string `gorm:"column:problem_key"`
	}
	if err := db.Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[SolvedPair{UserID: row.UserID, Platform: row.Platform, ProblemKey: row.ProblemKey}] = struct{}{}
	}
	return result, nil
}

// CountWindowAC 批量统计「刷题量」：任务窗口 [startAt,dueAt) 内 verdict=AC 的 (platform,problem_key) 去重题数。
// 窗口固定、过期不延长；直接查 submit_logs（spec §8.2 已定死口径）。
func (d *TaskDal) CountWindowAC(ctx context.Context, userIDs []int64, startAt, dueAt time.Time) (map[int64]int64, error) {
	return d.countWindowAC(d.db.WithContext(ctx), userIDs, startAt, dueAt)
}

// CountWindowACTx 事务内统计窗口 AC 去重题数（归档快照在任务行锁内构建）。
func (d *TaskDal) CountWindowACTx(tx *gorm.DB, userIDs []int64, startAt, dueAt time.Time) (map[int64]int64, error) {
	if tx == nil {
		return nil, fmt.Errorf("task dal: CountWindowACTx 需要事务")
	}
	return d.countWindowAC(tx, userIDs, startAt, dueAt)
}

func (d *TaskDal) countWindowAC(db *gorm.DB, userIDs []int64, startAt, dueAt time.Time) (map[int64]int64, error) {
	result := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 || !dueAt.After(startAt) {
		return result, nil
	}
	sql := fmt.Sprintf(
		"SELECT user_id, COUNT(DISTINCT (platform, problem_key)) AS cnt FROM submit_logs "+
			"WHERE user_id IN (%s) AND verdict = 'AC' AND time >= ? AND time < ? GROUP BY user_id",
		placeholders(len(userIDs)),
	)
	args := make([]any, 0, len(userIDs)+2)
	for _, id := range userIDs {
		args = append(args, id)
	}
	args = append(args, startAt, dueAt)
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		Cnt    int64 `gorm:"column:cnt"`
	}
	if err := db.Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.UserID] = row.Cnt
	}
	return result, nil
}

// DataSyncedAt 返回最近一次成功同步时间（任务页「数据同步至 xx」；全局口径）。
func (d *TaskDal) DataSyncedAt(ctx context.Context) (time.Time, error) {
	var value sql.NullTime
	row := d.db.WithContext(ctx).Raw("SELECT MAX(last_success_at) FROM spider_sync_statuses").Row()
	if err := row.Scan(&value); err != nil {
		return time.Time{}, err
	}
	if !value.Valid {
		return time.Time{}, nil
	}
	return value.Time, nil
}
