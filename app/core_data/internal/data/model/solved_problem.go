package model

import "time"

// UserSolvedProblem 精确去重过题物化表（v1：只保留首次 AC 时间，按题反查走 (platform,problem_key)）。
type UserSolvedProblem struct {
	UserID      int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform    string    `gorm:"column:platform;primaryKey;comment:平台"`
	ProblemKey  string    `gorm:"column:problem_key;primaryKey;comment:归一化题目键"`
	ProblemName string    `gorm:"column:problem_name;type:text;comment:题目名称"`
	FirstAcTime time.Time `gorm:"column:first_ac_time;comment:首次AC时间"`
}

// TableName 指定表名。
func (UserSolvedProblem) TableName() string { return "user_solved_problems" }
