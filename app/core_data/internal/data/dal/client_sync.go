package dal

import (
	"context"
	"time"

	"cwxu-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// gormClauseOnConflictDoNothing 返回 session_id 冲突即忽略的 clause，保证重复 start 幂等。
func gormClauseOnConflictDoNothing() clause.Expression {
	return clause.OnConflict{Columns: []clause.Column{{Name: "session_id"}}, DoNothing: true}
}

// ClientSyncDal 是 0006 客户端同步审计表的数据访问层。
type ClientSyncDal struct {
	db *gorm.DB
}

// NewClientSyncDal 构造客户端同步审计 DAL。
func NewClientSyncDal(db *gorm.DB) *ClientSyncDal { return &ClientSyncDal{db: db} }

// StartAudit 写入一条 running 审计；同一 session 重复 start 幂等。
func (d *ClientSyncDal) StartAudit(ctx context.Context, audit model.ClientSyncAudit) error {
	return d.db.WithContext(ctx).
		Clauses(gormClauseOnConflictDoNothing()).
		Create(&audit).Error
}

// UpdateProgress 更新进度计数（status 续期时也会调用）。
func (d *ClientSyncDal) UpdateProgress(ctx context.Context, sessionID string, processedPages, remoteCount int, inserted int64, restartCount int, now time.Time) error {
	return d.db.WithContext(ctx).Model(&model.ClientSyncAudit{}).
		Where("session_id = ?", sessionID).
		Updates(map[string]any{
			"processed_pages": processedPages,
			"remote_count":    remoteCount,
			"inserted":        inserted,
			"restart_count":   restartCount,
			"updated_at":      now,
		}).Error
}

// TerminateAudit 写终态（success/failed/terminated）。
func (d *ClientSyncDal) TerminateAudit(ctx context.Context, sessionID, status, completionReason, errorCode, errorMessage string, now time.Time) error {
	return d.db.WithContext(ctx).Model(&model.ClientSyncAudit{}).
		Where("session_id = ?", sessionID).
		Updates(map[string]any{
			"status":            status,
			"completion_reason": completionReason,
			"terminal_at":       now,
			"updated_at":        now,
			"error_code":        errorCode,
			"error_message":     errorMessage,
		}).Error
}
