package model

import "time"

// ClientSyncAudit 是浏览器插件同步会话审计（0006_client_sync_audits.sql）。
// 每次 start 写一行，终态更新；retention_until 供维护 worker 按保留期清理。
type ClientSyncAudit struct {
	SessionID        string     `gorm:"column:session_id;primaryKey;size:64"`
	AuthorizationID  int64      `gorm:"column:authorization_id;not null"`
	UserID           int64      `gorm:"column:user_id;not null;index"`
	Platform         string     `gorm:"column:platform;size:16;not null"`
	OjUID            string     `gorm:"column:oj_uid;size:64;not null;default:''"`
	ClientKind       string     `gorm:"column:client_kind;size:32;not null;default:''"`
	ClientVersion    string     `gorm:"column:client_version;size:32;not null;default:''"`
	Status           string     `gorm:"column:status;size:32;not null;default:'running'"`
	CompletionReason string     `gorm:"column:completion_reason;size:64;not null;default:''"`
	StartedAt        time.Time  `gorm:"column:started_at;not null"`
	UpdatedAt        time.Time  `gorm:"column:updated_at;not null"`
	TerminalAt       *time.Time `gorm:"column:terminal_at"`
	RetentionUntil   time.Time  `gorm:"column:retention_until;not null"`
	ProcessedPages   int        `gorm:"column:processed_pages;not null;default:0"`
	RemoteCount      int        `gorm:"column:remote_count;not null;default:0"`
	Inserted         int64      `gorm:"column:inserted;not null;default:0"`
	RestartCount     int        `gorm:"column:restart_count;not null;default:0"`
	ErrorCode        string     `gorm:"column:error_code;size:64;not null;default:''"`
	ErrorMessage     string     `gorm:"column:error_message;type:text;not null;default:''"`
}

// TableName 固定表名。
func (ClientSyncAudit) TableName() string { return "client_sync_audits" }

// ClientSyncPageReceipt 是分页幂等回执（同会话同 restart 同页只允许一条）。
type ClientSyncPageReceipt struct {
	SessionID    string    `gorm:"column:session_id;primaryKey;size:64"`
	Restart      int       `gorm:"column:restart;primaryKey;type:smallint"`
	Page         int       `gorm:"column:page;primaryKey"`
	Digest       string    `gorm:"column:digest;size:64;not null"`
	ResponseJSON string    `gorm:"column:response_json;type:jsonb;not null"`
	CreatedAt    time.Time `gorm:"column:created_at;not null"`
}

// TableName 固定表名。
func (ClientSyncPageReceipt) TableName() string { return "client_sync_page_receipts" }
