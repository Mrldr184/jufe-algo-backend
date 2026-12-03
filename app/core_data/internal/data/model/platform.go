package model

import "time"

type Platform struct {
	Id                     int64     `gorm:"primaryKey"`
	UserID                 int64     `gorm:"comment:用户ID"`
	Platform               string    `gorm:"comment:平台"`
	Username               string    `gorm:"comment:平台用户名"`
	BindingVersion         int       `gorm:"comment:绑定版本号"`
	PendingFullSync        bool      `gorm:"comment:待补全量同步"`
	ClientSyncHeadSubmitID string    `gorm:"column:client_sync_head_submit_id;comment:客户端增量同步断点ID"`
	CreatedAt              time.Time `gorm:"comment:创建时间"`
	UpdatedAt              time.Time `gorm:"comment:更新时间"`
}
