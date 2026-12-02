package model

import (
	"time"

	"gorm.io/gorm"
)

type GroupInvite struct {
	gorm.Model
	GroupId   int64     `gorm:"comment:团队ID;index"`
	InviterId int64     `gorm:"comment:邀请人用户ID;index"`
	InviteeId int64     `gorm:"comment:被邀请用户ID;index"`
	Status    string    `gorm:"comment:邀请状态;type:varchar(32);index"`
	ExpiresAt time.Time `gorm:"comment:邀请过期时间;default:(NOW() + INTERVAL '7 days')"`

	Group   Group `gorm:"foreignKey:GroupId;references:ID"`
	Inviter User  `gorm:"foreignKey:InviterId;references:ID"`
	Invitee User  `gorm:"foreignKey:InviteeId;references:ID"`
}
