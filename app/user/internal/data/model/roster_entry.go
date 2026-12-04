package model

import "time"

// 名单条目认领状态（roster_entries.claim_status）。
// absent：新一轮名单中消失但管理员未勾选「标离校」时只置 absent，不动用户状态（spec §5.3/§5.4）。
const (
	RosterClaimPending = "pending"
	RosterClaimClaimed = "claimed"
	RosterClaimLeft    = "left"
	RosterClaimAbsent  = "absent"
)

// RosterEntry 对应 migrations/0007 的 roster_entries 表（批次条目，不承载"当前名单"）。
type RosterEntry struct {
	ID          uint       `gorm:"primaryKey"`
	BatchID     int64      `gorm:"column:batch_id;not null"`
	RowNo       int        `gorm:"column:row_no;not null;default:0"`
	StudentID7  string     `gorm:"column:student_id_7;type:varchar(16);not null;default:''"`
	StudentID10 string     `gorm:"column:student_id_10;type:varchar(16);not null;default:''"`
	Name        string     `gorm:"column:name;type:varchar(128);not null"`
	College     string     `gorm:"column:college;type:varchar(128);not null;default:''"`
	Major       string     `gorm:"column:major;type:varchar(128);not null;default:''"`
	ClassName   string     `gorm:"column:class_name;type:varchar(128);not null;default:''"`
	UserID      int64      `gorm:"column:user_id;not null;default:0"`
	ClaimStatus string     `gorm:"column:claim_status;type:varchar(16);not null;default:'pending'"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	ClaimedAt   *time.Time `gorm:"column:claimed_at"`
}

func (RosterEntry) TableName() string { return "roster_entries" }
