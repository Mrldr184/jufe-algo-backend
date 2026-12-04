package model

import (
	"gorm.io/gorm"
)

// User 的字段与 migrations/0001+0007 对齐：
//   - 二期新增学号双列（7/10 位成对写入，DB CHECK 校验换算）、当前行政班/选班班外键、
//     账号状态（active/left/graduated/disabled）与测试号标记；
//   - 旧组模型（groups / group_invites / users.group_id）已按 0007 下线，不再保留 GroupId。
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

	StudentID7      *string `gorm:"column:student_id_7;type:varchar(16);comment:7 位学号（可为空）"`
	StudentID10     *string `gorm:"column:student_id_10;type:varchar(16);comment:10 位学号（可为空）"`
	ClassID         *int64  `gorm:"column:class_id;comment:当前行政班"`
	ElectiveClassID *int64  `gorm:"column:elective_class_id;comment:当前选班班"`
	Status          string  `gorm:"column:status;type:varchar(16);not null;default:'active';comment:账号状态 active/left/graduated/disabled"`
	IsTest          bool    `gorm:"column:is_test;not null;default:false;comment:测试号标记（排行榜排除）"`
}

// StudentID7OrEmpty / StudentID10OrEmpty 返回可空学号的字符串形式，供接口层直接使用。
func (u *User) StudentID7OrEmpty() string {
	if u == nil || u.StudentID7 == nil {
		return ""
	}
	return *u.StudentID7
}

func (u *User) StudentID10OrEmpty() string {
	if u == nil || u.StudentID10 == nil {
		return ""
	}
	return *u.StudentID10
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
