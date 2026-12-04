package model

import "time"

// 名单批次类型 / 状态（roster_batches.kind / status）。
const (
	RosterKindAdmin    = "admin"
	RosterKindElective = "elective"

	RosterBatchStatusPreviewed = "previewed"
	RosterBatchStatusCommitted = "committed"
	RosterBatchStatusFailed    = "failed"
)

// RosterBatch 对应 migrations/0007 的 roster_batches 表（导入批次）。
type RosterBatch struct {
	ID          uint       `gorm:"primaryKey"`
	Kind        string     `gorm:"column:kind;type:varchar(16);not null"`
	Term        string     `gorm:"column:term;type:varchar(16);not null"`
	FileName    string     `gorm:"column:file_name;type:varchar(255);not null;default:''"`
	UploadedBy  int64      `gorm:"column:uploaded_by;not null;default:0"`
	TotalRows   int        `gorm:"column:total_rows;not null;default:0"`
	AddedRows   int        `gorm:"column:added_rows;not null;default:0"`
	UpdatedRows int        `gorm:"column:updated_rows;not null;default:0"`
	RemovedRows int        `gorm:"column:removed_rows;not null;default:0"`
	Status      string     `gorm:"column:status;type:varchar(16);not null;default:'previewed'"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	CommittedAt *time.Time `gorm:"column:committed_at"`
}

func (RosterBatch) TableName() string { return "roster_batches" }
