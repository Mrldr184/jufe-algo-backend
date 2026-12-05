package model

import (
	"gorm.io/gorm"
)

// User 的字段与 migrations/0001_v1_baseline.sql 对齐（v1）：
//   - 学号只有单列 student_id VARCHAR(10)（可空：教师/管理员无学号）；
//     student_id_7 是 DB 生成列（substr(student_id,3,3)||substr(student_id,7,4)），
//     本模型以 gorm:"->" 标记为只读派生列——任何写路径都只能写 student_id，禁止写 student_id_7；
//   - 当前行政班/选班班外键、账号状态（active/left/graduated/disabled）与测试号标记保留；
//   - 旧组模型（groups / group_invites / users.group_id）已下线，不再保留 GroupId。
type User struct {
	gorm.Model
	Username     string `gorm:"comment:用户名"`
	Password     string `gorm:"comment:密码"`
	Avatar       string `gorm:"comment:头像"`
	Name         string `gorm:"comment:姓名"`
	Email        string `gorm:"comment:邮箱"`
	RoleID       int    `gorm:"comment:角色ID;default:0"` // 0=学生 1=助教 2=管理员 3=教师
	EmailEnabled bool   `gorm:"comment:邮件发送开关;default:true"`
	TokenVersion int    `gorm:"comment:令牌版本号，改密/改角色/删号时自增以吊销旧 JWT;default:1"`

	// StudentID 是唯一可写的学号列（10 位，varchar(10)）。
	StudentID *string `gorm:"column:student_id;type:varchar(10);comment:10 位学号（教师/管理员为空）"`
	// StudentID7 是 DB 生成列（CHAR(7) STORED），只读；由 student_id 派生，禁止任何写路径。
	StudentID7      *string `gorm:"column:student_id_7;type:char(7);->;comment:7 位学号（生成列，只读派生）"`
	ClassID         *int64  `gorm:"column:class_id;comment:当前行政班"`
	ElectiveClassID *int64  `gorm:"column:elective_class_id;comment:当前选班班"`
	Status          string  `gorm:"column:status;type:varchar(16);not null;default:'active';comment:账号状态 active/left/graduated/disabled"`
	IsTest          bool    `gorm:"column:is_test;not null;default:false;comment:测试号标记（排行榜排除）"`
}

// StudentID7OrEmpty 返回生成列派生的 7 位学号（教师/管理员为空串），只读。
func (u *User) StudentID7OrEmpty() string {
	if u == nil || u.StudentID7 == nil {
		return ""
	}
	return *u.StudentID7
}

// StudentIDOrEmpty 返回唯一学号列 student_id 的字符串形式（未填为空串）。
func (u *User) StudentIDOrEmpty() string {
	if u == nil || u.StudentID == nil {
		return ""
	}
	return *u.StudentID
}

// ClassIDOrZero / ElectiveClassIDOrZero 返回可空班级外键的 int64 形式。
func (u *User) ClassIDOrZero() int64 {
	if u == nil || u.ClassID == nil {
		return 0
	}
	return *u.ClassID
}

func (u *User) ElectiveClassIDOrZero() int64 {
	if u == nil || u.ElectiveClassID == nil {
		return 0
	}
	return *u.ElectiveClassID
}
