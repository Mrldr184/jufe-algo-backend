package user

import (
	"context"
	"fmt"

	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/user/internal/data/model"

	"gorm.io/gorm"
)

// userBridge 是 contracts.UserBridge 的进程内实现，直接读本模块自己的 users 表。
// 它不依赖任何 core_data 表，也不做网络调用。
type userBridge struct {
	db *gorm.DB
}

func newUserBridge(db *gorm.DB) *userBridge {
	return &userBridge{db: db}
}

// GetUserIdsByGroup 返回某个组下的全部用户 ID。
func (b *userBridge) GetUserIdsByGroup(ctx context.Context, groupID int64) ([]int64, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	var ids []int64
	if err := b.db.WithContext(ctx).Model(&model.User{}).
		Where("group_id = ?", groupID).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

// GetUsersByIDs 批量返回用户摘要，供排行榜等场景一次取齐。
func (b *userBridge) GetUsersByIDs(ctx context.Context, userIDs []int64) (map[int64]contracts.UserBrief, error) {
	result := make(map[int64]contracts.UserBrief, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	var users []model.User
	if err := b.db.WithContext(ctx).
		Select("id, username, name, avatar, group_id, email, role_id, email_enabled").
		Where("id IN ?", userIDs).
		Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		result[int64(u.ID)] = toUserBrief(u)
	}
	return result, nil
}

// GetUserBrief 返回单个用户摘要；用户不存在时返回明确错误。
func (b *userBridge) GetUserBrief(ctx context.Context, userID int64) (*contracts.UserBrief, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("user bridge: 数据库未初始化")
	}
	var user model.User
	if err := b.db.WithContext(ctx).
		Select("id, username, name, avatar, group_id, email, role_id, email_enabled").
		Where("id = ?", userID).
		First(&user).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("用户 %d 不存在", userID)
		}
		return nil, err
	}
	brief := toUserBrief(user)
	return &brief, nil
}

func toUserBrief(user model.User) contracts.UserBrief {
	return contracts.UserBrief{
		UserID:       int64(user.ID),
		Username:     user.Username,
		Name:         user.Name,
		Avatar:       user.Avatar,
		GroupID:      user.GroupId,
		Email:        user.Email,
		RoleID:       user.RoleID,
		EmailEnabled: user.EmailEnabled,
	}
}
