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

// UserPlatformDailyStats 外部平台每日提交汇总表（每活跃日 1 行，约 365~700 行/活跃用户）。
// 支撑提交热力图与时间段提交统计，500 名活跃学生全库体积约十余 MB。
type UserPlatformDailyStats struct {
	UserID    int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform  string    `gorm:"column:platform;primaryKey;comment:平台"`
	StatDate  time.Time `gorm:"column:stat_date;type:date;primaryKey;comment:统计日期(Asia/Shanghai)"`
	SubmitCnt int       `gorm:"column:submit_cnt;comment:当日提交总数"`
	UpdatedAt time.Time `gorm:"column:updated_at;comment:更新时间"`
}

func (UserPlatformDailyStats) TableName() string { return "user_platform_daily_stats" }
