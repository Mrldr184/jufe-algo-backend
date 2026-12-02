package model

import "time"

// Contest 比赛主体（原 contest_logs 拆分出的比赛表）。
type Contest struct {
	ID          int64      `gorm:"primaryKey;autoIncrement;comment:比赛记录ID"`
	Platform    string     `gorm:"comment:平台;uniqueIndex:uq_contests_platform_contest_id"`
	ContestId   string     `gorm:"comment:比赛ID;uniqueIndex:uq_contests_platform_contest_id"`
	ContestName string     `gorm:"type:text;comment:比赛名称"`
	ContestUrl  string     `gorm:"type:text;comment:比赛链接"`
	TotalCount  int        `gorm:"comment:总题数"`
	Time        *time.Time `gorm:"comment:比赛开始时间"`
	EndTime     *time.Time `gorm:"comment:比赛结束时间"`
	CreatedAt   time.Time  `gorm:"comment:创建时间"`
	UpdatedAt   time.Time  `gorm:"comment:更新时间"`
}

// TableName 指定表名。
func (Contest) TableName() string { return "contests" }

// ContestParticipation 用户在某场比赛中的参与与成绩。
type ContestParticipation struct {
	ContestRefID int64     `gorm:"column:contest_ref_id;primaryKey;comment:比赛记录ID"`
	UserID       int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Rank         int       `gorm:"column:rank;comment:排名"`
	AcCount      int       `gorm:"column:ac_count;comment:过题数"`
	TotalCount   int       `gorm:"column:total_count;comment:总题数"`
	UpdatedAt    time.Time `gorm:"column:updated_at;comment:更新时间"`
}

// TableName 指定表名。
func (ContestParticipation) TableName() string { return "contest_participations" }
