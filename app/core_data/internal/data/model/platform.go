package model

import "time"

// Platform 是用户与 OJ 平台的绑定关系（v1：只存绑定本身）。
// 同步进度/断点/待补全量标记全部在 SpiderSyncStatus，不在这里。
type Platform struct {
	Id             int64     `gorm:"column:id;primaryKey;comment:绑定ID"`
	UserID         int64     `gorm:"column:user_id;comment:用户ID"`
	Platform       string    `gorm:"column:platform;comment:平台"`
	Username       string    `gorm:"column:username;comment:平台用户名"`
	BindingVersion int       `gorm:"column:binding_version;comment:绑定版本号（换绑 +1）"`
	BoundAt        time.Time `gorm:"column:bound_at;comment:绑定时间（换绑时更新）"`
	CreatedAt      time.Time `gorm:"column:created_at;comment:创建时间"`
	UpdatedAt      time.Time `gorm:"column:updated_at;comment:更新时间"`
}
