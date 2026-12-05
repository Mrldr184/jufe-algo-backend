package model

import (
	"encoding/json"
	"time"
)

// ContestEvent 是 contest_calendar（平台赛历）的一行。
//
// 与「我参加的」contests/contest_participations 完全分表：赛历以平台为主体，
// 不依赖是否有学生参赛；phase 不落库，由查询时按 start_at/end_at 与 now() 计算。
type ContestEvent struct {
	ID                int64           `gorm:"column:id;primaryKey;autoIncrement;comment:赛历行ID"`
	Platform          string          `gorm:"column:platform;comment:平台"`
	PlatformContestID string          `gorm:"column:platform_contest_id;comment:平台内比赛ID（力扣为稳定 hash）"`
	Title             string          `gorm:"column:title;type:text;comment:比赛名称"`
	URL               string          `gorm:"column:url;type:text;comment:比赛链接"`
	StartAt           time.Time       `gorm:"column:start_at;comment:开始时间（UTC）"`
	DurationSeconds   int             `gorm:"column:duration_seconds;comment:比赛时长（秒）"`
	EndAt             time.Time       `gorm:"column:end_at;comment:结束时间（写入方显式计算，不用生成列）"`
	RuleType          string          `gorm:"column:rule_type;comment:赛制/类型（CF/ICPC/IOI/ABC/ARC/Weekly…）"`
	Kind              string          `gorm:"column:kind;comment:比赛种类（当前统一 other）"`
	Source            string          `gorm:"column:source;comment:数据来源 api/html/graphql/manual"`
	Raw               json.RawMessage `gorm:"column:raw;type:jsonb;comment:平台原始数据（合法 JSONB）"`
	FirstSeenAt       time.Time       `gorm:"column:first_seen_at;comment:首次抓取时间（upsert 不覆盖）"`
	LastSeenAt        time.Time       `gorm:"column:last_seen_at;comment:最近抓取时间（每轮刷新）"`
	CreatedAt         time.Time       `gorm:"column:created_at;comment:创建时间"`
	UpdatedAt         time.Time       `gorm:"column:updated_at;comment:更新时间"`
}

// TableName 固定表名。
func (ContestEvent) TableName() string { return "contest_calendar" }
