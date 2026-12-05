package model

import "time"

// UserPlatformStats 外部平台生涯汇总表（每用户每平台 1 行）。
// 用于力扣中国站等仅提供聚合总数的平台，避免向 submit_logs 写入大量合成假行。
type UserPlatformStats struct {
	UserID           int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform         string    `gorm:"column:platform;primaryKey;comment:平台"`
	TotalSubmits     int       `gorm:"column:total_submits;comment:生涯总提交数"`
	AcSubmits        int       `gorm:"column:ac_submits;comment:生涯AC提交次数"`
	TotalAc          int       `gorm:"column:total_ac;comment:生涯总过题数"`
	RecentLogsSource string    `gorm:"column:recent_logs_source;comment:近期明细实际数据源(recent_submissions/recent_ac)"`
	UpdatedAt        time.Time `gorm:"column:updated_at;comment:更新时间"`
}

func (UserPlatformStats) TableName() string { return "user_platform_stats" }

// UserPlatformDailyStats 外部平台每日提交汇总表（每活跃日 1 行）。
//
// v1 口径：本表只服务「没有完整提交流水」的平台（当前仅力扣中国站）的每日提交数，
// 热力图/时段统计对有完整流水的平台直接聚合 submit_logs，不读本表。
// 力扣公开接口只给每日提交数、没有当日 AC 明细，故 ac_submits / ac_count 恒写 0（列预留）。
type UserPlatformDailyStats struct {
	UserID    int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform  string    `gorm:"column:platform;primaryKey;comment:平台"`
	StatDate  time.Time `gorm:"column:stat_date;type:date;primaryKey;comment:统计日期(Asia/Shanghai)"`
	Submits   int       `gorm:"column:submits;comment:当日提交总数"`
	AcSubmits int       `gorm:"column:ac_submits;comment:当日AC提交数（v1 预留，力扣无 AC 日明细写 0）"`
	AcCount   int       `gorm:"column:ac_count;comment:当日AC题数（v1 预留，力扣无 AC 日明细写 0）"`
	UpdatedAt time.Time `gorm:"column:updated_at;comment:更新时间"`
}

func (UserPlatformDailyStats) TableName() string { return "user_platform_daily_stats" }
