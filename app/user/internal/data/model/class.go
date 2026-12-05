package model

import "time"

// 班级类型（classes.type）：行政班 / 选班班。
const (
	ClassTypeAdmin    = "admin"
	ClassTypeElective = "elective"
)

// 班级状态：active 在用；archived 软删（有学生引用时禁止物理删除，只能归档）。
const (
	ClassStatusActive   = "active"
	ClassStatusArchived = "archived"
)

// Class 对应 migrations/0001_v1_baseline.sql 的 classes 表（v1：无学期/年级/班主任）。
// 唯一口径：UNIQUE(type, LOWER(name)) WHERE status='active'。
type Class struct {
	ID        uint      `gorm:"primaryKey"`
	Type      string    `gorm:"column:type;type:varchar(16);not null;comment:admin=行政班 elective=选班班"`
	Name      string    `gorm:"column:name;type:varchar(128);not null;comment:班级名称"`
	College   string    `gorm:"column:college;type:varchar(128);not null;default:''"`
	Major     string    `gorm:"column:major;type:varchar(128);not null;default:''"`
	Status    string    `gorm:"column:status;type:varchar(16);not null;default:'active'"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

// TableName 班级表名固定为 classes（GORM 默认会推导成 classes，这里显式声明避免改名策略变化）。
func (Class) TableName() string { return "classes" }
