package model

import "time"

// SystemConfig 对应 migrations/0001_v1_baseline.sql 的 system_configs 表（v1）：
// key 即主键（无 id / created_at / deleted_at），只保留教师邀请码等运行配置。
type SystemConfig struct {
	Key       string    `gorm:"column:key;type:varchar(128);primaryKey;comment:配置键"`
	Value     string    `gorm:"column:value;type:text;not null;default:'';comment:配置值"`
	UpdatedBy int64     `gorm:"column:updated_by;not null;default:0;comment:最后更新人"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null;comment:更新时间"`
}

func (SystemConfig) TableName() string { return "system_configs" }
