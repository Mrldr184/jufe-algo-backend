package model

import (
	"encoding/json"
	"time"
)

// 名单批次类型 / 状态（roster_batches.kind / status）。
const (
	RosterKindAdmin    = "admin"
	RosterKindElective = "elective"

	RosterBatchStatusPreviewed = "previewed"
	RosterBatchStatusCommitted = "committed"
	RosterBatchStatusAborted   = "aborted"
	RosterBatchStatusFailed    = "failed"
)

// RosterBatch 对应 migrations/0001_v1_baseline.sql 的 roster_batches 表（v1：无学期/无移除计数）。
// diff_json 存逐人对比结果（只含 addedRows/updatedRows，未变只计数），preview 落库、commit 时重算覆盖。
type RosterBatch struct {
	ID              uint            `gorm:"primaryKey"`
	Kind            string          `gorm:"column:kind;type:varchar(16);not null"`
	FileName        string          `gorm:"column:file_name;type:varchar(255);not null;default:''"`
	FileSizeBytes   int64           `gorm:"column:file_size_bytes;not null;default:0"`
	FileSha256      string          `gorm:"column:file_sha256;type:char(64);not null;default:''"`
	TemplateVersion string          `gorm:"column:template_version;type:varchar(16);not null;default:'v1'"`
	ParserVersion   string          `gorm:"column:parser_version;type:varchar(32);not null;default:''"`
	UploadedBy      int64           `gorm:"column:uploaded_by;not null;default:0"`
	TotalRows       int             `gorm:"column:total_rows;not null;default:0"`
	AddedRows       int             `gorm:"column:added_rows;not null;default:0"`
	UpdatedRows     int             `gorm:"column:updated_rows;not null;default:0"`
	Status          string          `gorm:"column:status;type:varchar(16);not null;default:'previewed'"`
	DiffJSON        json.RawMessage `gorm:"column:diff_json;type:jsonb;comment:逐人对比结果（preview 落库，commit 重算覆盖）"`
	ErrorCode       string          `gorm:"column:error_code;type:varchar(64);not null;default:''"`
	ErrorMessage    string          `gorm:"column:error_message;type:text;not null;default:''"`
	CreatedAt       time.Time       `gorm:"column:created_at"`
	CommittedAt     *time.Time      `gorm:"column:committed_at"`
	AbortedAt       *time.Time      `gorm:"column:aborted_at"`
}

func (RosterBatch) TableName() string { return "roster_batches" }
