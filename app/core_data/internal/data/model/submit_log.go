package model

import "time"

// SubmitLog 是提交事实表的一行（v1 列名：contest_id / problem_name / language / raw_status / created_at）。
// 对外 interface（proto/JSON）字段名仍是 contest/problem/lang，仅 DB 列名变化，映射在 service 层。
type SubmitLog struct {
	ID          uint      `gorm:"column:id;primaryKey;comment:ID"`
	UserID      int64     `gorm:"column:user_id;comment:用户ID;uniqueIndex:uq_submit_logs_user_platform_submit"`
	Platform    string    `gorm:"column:platform;comment:平台;uniqueIndex:uq_submit_logs_user_platform_submit"`
	SubmitID    string    `gorm:"column:submit_id;comment:提交ID;uniqueIndex:uq_submit_logs_user_platform_submit"`
	ContestID   string    `gorm:"column:contest_id;comment:比赛ID"`
	ProblemKey  string    `gorm:"column:problem_key;comment:归一化题目键"`
	ProblemName string    `gorm:"column:problem_name;comment:题目名称"`
	Verdict     string    `gorm:"column:verdict;comment:归一化结果（9 值枚举）"`
	Language    string    `gorm:"column:language;comment:语言"`
	RawStatus   string    `gorm:"column:raw_status;comment:平台原始状态（审计用）"`
	Time        time.Time `gorm:"column:time;comment:提交时间"`
	CreatedAt   time.Time `gorm:"column:created_at;comment:入库时间"`
}
