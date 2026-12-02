package model

import "time"

type SubmitLog struct {
	ID         uint      `gorm:"comment:ID"`
	Platform   string    `gorm:"comment:平台;uniqueIndex:uq_submit_logs_user_platform_submit"`
	UserID     int64     `gorm:"comment:用户ID;uniqueIndex:uq_submit_logs_user_platform_submit"`
	SubmitID   string    `gorm:"comment:提交ID;uniqueIndex:uq_submit_logs_user_platform_submit"`
	Contest    string    `gorm:"comment:比赛名称"`
	Problem    string    `gorm:"comment:问题"`
	ProblemKey string    `gorm:"column:problem_key;comment:归一化题目键"`
	Lang       string    `gorm:"comment:语言"`
	Verdict    string    `gorm:"column:verdict;comment:归一化结果（9 值枚举）"`
	RawStatus  string    `gorm:"column:raw_status;comment:平台原始状态"`
	Time       time.Time `gorm:"comment:提交时间;index"`
}
