package model

// 二期任务系统模型（spec §8.1 / migrations/0001_v1_baseline.sql）。
//
// 设计要点（R20-A）：
//   - 自动判定结果（指定题/刷题量）查询时实时计算、不落库；
//   - task_item_checks 只记录人工确认/覆盖，人工确认优先于自动判定；
//   - 任务只能归档、不物理删除；归档时写 task_snapshots 固化历史完成记录。

import "time"

// 任务状态（tasks.status）。
const (
	TaskStatusActive   = "active"
	TaskStatusArchived = "archived"
)

// Item 类型（task_items.item_type）。
const (
	TaskItemTypeProblem = "problem" // 指定题：user_solved_problems 是否存在
	TaskItemTypeCount   = "count"   // 刷题量：[start_at,due_at) 内 AC 去重题数 ≥ target_count
	TaskItemTypeManual  = "manual"  // 手动任务：仅人工确认
)

// 任务对象类型（task_targets.target_type）。
const (
	TaskTargetTypeClass = "class"
	TaskTargetTypeTeam  = "team"
	TaskTargetTypeUser  = "user"
)

// OrgTeamRoleLeader 是 team_members.role 的组长取值（跨模块只读值，避免 core_data import user 内部模型）。
const OrgTeamRoleLeader = "leader"

// TaskProblemPlatforms 是允许作为「指定题」item 的平台名单（spec §8.2）。
// 只有具备完整提交流水的平台才能用 user_solved_problems 精确判定；
// 力扣（LeetCode）只有汇总/近期明细，只能出现在刷题量或手动项。
var TaskProblemPlatforms = []string{"CodeForces", "AtCoder", "NowCoder", "LuoGu", "QOJ"}

// IsTaskProblemPlatform 判断平台是否允许用于「指定题」判定。
func IsTaskProblemPlatform(platform string) bool {
	for _, allowed := range TaskProblemPlatforms {
		if platform == allowed {
			return true
		}
	}
	return false
}

// Task 对应 migrations/0001_v1_baseline.sql 的 tasks 表。
type Task struct {
	ID          uint       `gorm:"primaryKey"`
	Title       string     `gorm:"column:title;type:varchar(200);not null"`
	Description string     `gorm:"column:description;type:text;not null;default:''"`
	CreatorID   int64      `gorm:"column:creator_id;not null"`
	CreatorRole int        `gorm:"column:creator_role;not null;default:0"`
	StartAt     time.Time  `gorm:"column:start_at;not null"`
	DueAt       time.Time  `gorm:"column:due_at;not null"`
	Status      string     `gorm:"column:status;type:varchar(16);not null;default:'active'"`
	ArchivedBy  int64      `gorm:"column:archived_by;not null;default:0"`
	ArchivedAt  *time.Time `gorm:"column:archived_at"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at"`
}

// TableName 表名固定为 tasks。
func (Task) TableName() string { return "tasks" }

// IsArchived 任务是否已归档。
func (t *Task) IsArchived() bool {
	return t != nil && t.Status == TaskStatusArchived
}

// IsExpired 任务是否已过截止时间（宽限语义：过期仍可完成/补勾，但刷题量窗口不再延长）。
func (t *Task) IsExpired(now time.Time) bool {
	return t != nil && !now.Before(t.DueAt)
}

// TaskItem 对应 migrations/0001_v1_baseline.sql 的 task_items 表。
type TaskItem struct {
	ID          uint   `gorm:"primaryKey"`
	TaskID      int64  `gorm:"column:task_id;not null"`
	ItemType    string `gorm:"column:item_type;type:varchar(16);not null"`
	Sort        int    `gorm:"column:sort;not null;default:0"`
	Platform    string `gorm:"column:platform;type:varchar(16)"`
	ProblemKey  string `gorm:"column:problem_key;type:varchar(255)"`
	ProblemName string `gorm:"column:problem_name;type:text"`
	ProblemURL  string `gorm:"column:problem_url;type:text"`
	TargetCount *int   `gorm:"column:target_count"`
	ManualTitle string `gorm:"column:manual_title;type:varchar(200)"`
	ManualDesc  string `gorm:"column:manual_desc;type:text"`
}

// TableName 表名固定为 task_items。
func (TaskItem) TableName() string { return "task_items" }

// TaskTarget 对应 migrations/0001_v1_baseline.sql 的 task_targets 表。
type TaskTarget struct {
	ID         uint   `gorm:"primaryKey"`
	TaskID     int64  `gorm:"column:task_id;not null"`
	TargetType string `gorm:"column:target_type;type:varchar(16);not null"`
	TargetID   int64  `gorm:"column:target_id;not null"`
}

// TableName 表名固定为 task_targets。
func (TaskTarget) TableName() string { return "task_targets" }

// TaskItemCheck 对应 migrations/0001_v1_baseline.sql 的 task_item_checks 表（人工确认/覆盖）。
type TaskItemCheck struct {
	TaskID    int64     `gorm:"column:task_id;not null"`
	ItemID    int64     `gorm:"column:item_id;not null"`
	UserID    int64     `gorm:"column:user_id;not null"`
	CheckedBy int64     `gorm:"column:checked_by;not null"`
	Note      string    `gorm:"column:note;type:varchar(200);not null;default:''"`
	CheckedAt time.Time `gorm:"column:checked_at"`
}

// TableName 表名固定为 task_item_checks。
func (TaskItemCheck) TableName() string { return "task_item_checks" }

// TaskSnapshot 对应 migrations/0001_v1_baseline.sql 的 task_snapshots 表（归档快照，payload 为 JSONB）。
type TaskSnapshot struct {
	TaskID  int64  `gorm:"column:task_id;primaryKey"`
	Payload string `gorm:"column:payload;type:jsonb;not null"`
}

// TableName 表名固定为 task_snapshots。
func (TaskSnapshot) TableName() string { return "task_snapshots" }
