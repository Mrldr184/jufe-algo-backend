package model

import "time"

// UserSolvedProblem 精确去重过题物化表，按 user_id + platform + problem_key 唯一。
type UserSolvedProblem struct {
	UserID       int64     `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform     string    `gorm:"column:platform;primaryKey;comment:平台"`
	ProblemKey   string    `gorm:"column:problem_key;primaryKey;comment:归一化题目键"`
	ProblemName  string    `gorm:"column:problem_name;type:text;comment:题目名称"`
	FirstAcAt    time.Time `gorm:"column:first_ac_at;comment:首次AC时间"`
	LastAcAt     time.Time `gorm:"column:last_ac_at;comment:最近AC时间"`
	AcSubmits    int       `gorm:"column:ac_submits;comment:AC提交数"`
	TotalSubmits int       `gorm:"column:total_submits;comment:总提交数"`
}

// TableName 指定表名。
func (UserSolvedProblem) TableName() string { return "user_solved_problems" }
