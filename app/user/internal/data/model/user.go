package model

import (
	"gorm.io/gorm"
)

type User struct {
	gorm.Model
	Username     string `gorm:"comment:用户名"`
	Password     string `gorm:"comment:密码"`
	Avatar       string `gorm:"comment:头像"`
	Name         string `gorm:"comment:姓名"`
	Email        string `gorm:"comment:邮箱"`
	GroupId      int64  `gorm:"comment:组id"`
	Group        Group  `gorm:"foreignKey:GroupId;references:ID"`
	RoleID       int    `gorm:"comment:角色ID;default:0"` // 0=普通用户 1=教练(教师) 2=管理员
	EmailEnabled bool   `gorm:"comment:邮件发送开关;default:true"`
	TokenVersion int    `gorm:"comment:令牌版本号，改密/改角色/删号时自增以吊销旧 JWT;default:1"`
}
