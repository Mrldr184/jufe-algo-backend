package model

// 二期团队模型（spec §7.1 / 迁移 0008）：申请制，无邀请、无黑名单。
//   - teams：团队主体；status=active|disbanded，解散只改状态（历史可查），成员行删除。
//   - team_members：一人同时只能进 1 个团队（迁移里有 user_id 唯一索引），含队长共 10 人。
//   - team_applications：同队同人只允许一条 pending；viewed_by_applicant 供学生端红点。

import "time"

// 团队状态（teams.status）。
const (
	TeamStatusActive    = "active"
	TeamStatusDisbanded = "disbanded"
)

// 团队内角色（team_members.role）。
const (
	TeamMemberRoleLeader = "leader"
	TeamMemberRoleMember = "member"
)

// 申请状态（team_applications.status）。
const (
	TeamApplicationPending   = "pending"
	TeamApplicationApproved  = "approved"
	TeamApplicationRejected  = "rejected"
	TeamApplicationCancelled = "cancelled"
)

// Team 对应 migrations/0008 的 teams 表。
type Team struct {
	ID           uint      `gorm:"primaryKey"`
	Name         string    `gorm:"column:name;type:varchar(64);not null"`
	Intro        string    `gorm:"column:intro;type:text;not null;default:''"`
	Announcement string    `gorm:"column:announcement;type:text;not null;default:''"`
	LeaderID     int64     `gorm:"column:leader_id;not null"`
	Status       string    `gorm:"column:status;type:varchar(16);not null;default:'active'"`
	CreatedAt    time.Time `gorm:"column:created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

// TableName 表名固定为 teams。
func (Team) TableName() string { return "teams" }

// TeamMember 对应 migrations/0008 的 team_members 表（联合主键）。
type TeamMember struct {
	TeamID   int64     `gorm:"column:team_id;primaryKey"`
	UserID   int64     `gorm:"column:user_id;primaryKey"`
	Role     string    `gorm:"column:role;type:varchar(16);not null;default:'member'"`
	JoinedAt time.Time `gorm:"column:joined_at"`
}

// TableName 表名固定为 team_members。
func (TeamMember) TableName() string { return "team_members" }

// TeamApplication 对应 migrations/0008 的 team_applications 表。
type TeamApplication struct {
	ID                uint       `gorm:"primaryKey"`
	TeamID            int64      `gorm:"column:team_id;not null"`
	UserID            int64      `gorm:"column:user_id;not null"`
	Reason            string     `gorm:"column:reason;type:text;not null;default:''"`
	Status            string     `gorm:"column:status;type:varchar(16);not null;default:'pending'"`
	ViewedByApplicant bool       `gorm:"column:viewed_by_applicant;not null;default:false"`
	ReviewerID        int64      `gorm:"column:reviewer_id;not null;default:0"`
	CreatedAt         time.Time  `gorm:"column:created_at"`
	ReviewedAt        *time.Time `gorm:"column:reviewed_at"`
}

// TableName 表名固定为 team_applications。
func (TeamApplication) TableName() string { return "team_applications" }

// IsActive 团队是否处于 active 状态（解散团队不参与列表/审批/入队）。
func (t *Team) IsActive() bool {
	return t != nil && t.Status == TeamStatusActive
}
