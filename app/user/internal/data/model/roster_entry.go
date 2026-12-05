package model

import (
	"encoding/json"
	"time"
)

// 名单条目认领状态（roster_entries.claim_status）。
// v1 不再自动推断移除，left/absent 仅保留枚举值，导入流程不会再写入。
const (
	RosterClaimPending = "pending"
	RosterClaimClaimed = "claimed"
	RosterClaimLeft    = "left"
	RosterClaimAbsent  = "absent"
)

// RosterEntry 对应 migrations/0001_v1_baseline.sql 的 roster_entries 表（批次行快照）。
// v1：kind 冗余、单学号 student_id(10 位) + 生成列 student_id_7（只读）、source_row 原始单元格、
// errors 默认 []、committed_at 提交时写入；旧双学号列/认领时间列已不存在。
type RosterEntry struct {
	ID          uint            `gorm:"primaryKey"`
	Kind        string          `gorm:"column:kind;type:varchar(16);not null"`
	BatchID     int64           `gorm:"column:batch_id;not null"`
	RowNo       int             `gorm:"column:row_no;not null;default:0"`
	StudentID   string          `gorm:"column:student_id;type:varchar(10);not null"`
	StudentID7  string          `gorm:"column:student_id_7;type:char(7);->;comment:7 位学号（生成列，只读派生）"`
	Name        string          `gorm:"column:name;type:varchar(128);not null"`
	College     string          `gorm:"column:college;type:varchar(128);not null;default:''"`
	Major       string          `gorm:"column:major;type:varchar(128);not null;default:''"`
	ClassName   string          `gorm:"column:class_name;type:varchar(128);not null;default:''"`
	UserID      int64           `gorm:"column:user_id;not null;default:0"`
	ClaimStatus string          `gorm:"column:claim_status;type:varchar(16);not null;default:'pending'"`
	SourceRow   json.RawMessage `gorm:"column:source_row;type:jsonb;comment:原始单元格（表头 → 单元格值）"`
	Errors      json.RawMessage `gorm:"column:errors;type:jsonb;not null;default:'[]'"`
	CreatedAt   time.Time       `gorm:"column:created_at"`
	CommittedAt *time.Time      `gorm:"column:committed_at"`
}

func (RosterEntry) TableName() string { return "roster_entries" }
