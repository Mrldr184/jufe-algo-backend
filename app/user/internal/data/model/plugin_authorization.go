package model

import "time"

// PluginAuthorization 是阶段 2 洛谷/QOJ 浏览器插件的设备授权。
// 对应迁移 0005_plugin_authorizations.sql；明文 device_token 只在发放时返回一次，
// 库里只落 "sha256:" + hex(token_hash)，绝不持久化明文。
type PluginAuthorization struct {
	ID            uint       `gorm:"primaryKey;column:id"`
	UserID        int64      `gorm:"column:user_id;not null"`
	Provider      string     `gorm:"column:provider;size:16;not null"`
	Platform      string     `gorm:"column:platform;size:16;not null"`
	OjUID         string     `gorm:"column:oj_uid;size:64;not null"`
	ClientKind    string     `gorm:"column:client_kind;size:32;not null"`
	ClientVersion string     `gorm:"column:client_version;size:32;not null"`
	TokenHash     string     `gorm:"column:token_hash;size:80;not null;uniqueIndex"`
	RiskVersion   string     `gorm:"column:risk_version;size:32;not null"`
	Scope         string     `gorm:"column:scope;size:64;not null"`
	AcceptedAt    time.Time  `gorm:"column:accepted_at;not null"`
	ExpiresAt     time.Time  `gorm:"column:expires_at;not null"`
	LastUsedAt    *time.Time `gorm:"column:last_used_at"`
	RevokedAt     *time.Time `gorm:"column:revoked_at"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

// TableName 固定表名，避免 GORM 复数化规则变化。
func (PluginAuthorization) TableName() string { return "plugin_authorizations" }
