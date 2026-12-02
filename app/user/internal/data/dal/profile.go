package dal

import (
	"context"
	data2 "cwxu-algo/app/common/data"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/model"
	"errors"
	"fmt"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type ProfileDal struct {
	db  *gorm.DB
	rdb *redis.Client
}

func NewProfileDal(data *data.Data) *ProfileDal {
	return &ProfileDal{db: data.DB, rdb: data.RDB}
}

// GetById 根据Id获取用户详细信息
func (d *ProfileDal) GetById(ctx context.Context, userId int64) (*model.User, error) {
	var profile model.User
	err := d.db.WithContext(ctx).Where("id = ?", userId).First(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("没有找到相关用户信息")
	} else if err != nil {
		return nil, fmt.Errorf("未知错误 %s", err.Error())
	}
	return &profile, nil
}

// GetByName 根据姓名模糊查询用户信息
func (d *ProfileDal) GetByName(ctx context.Context, name string) ([]*model.User, error) {
	var userList []*model.User
	err := d.db.Select("id, name").Where("name LIKE ?", "%"+name+"%").Limit(5).Find(&userList).Error
	if err != nil {
		return nil, err
	}
	return userList, nil
}

// Update 更新用户信息（DATA-05）。
// 只更新显式允许且非空的字段，避免把未传字段写成零值；并检查 Updates 返回错误。
func (d *ProfileDal) Update(ctx context.Context, profile model.User) error {
	cacheKey := fmt.Sprintf("user:%d:profile", profile.ID)
	return data2.UpdateCacheDal(ctx, d.rdb, cacheKey, func() error {
		updates := make(map[string]interface{}, 3)
		if profile.Avatar != "" {
			updates["avatar"] = profile.Avatar
		}
		if profile.Email != "" {
			updates["email"] = profile.Email
		}
		if profile.Name != "" {
			updates["name"] = profile.Name
		}
		if len(updates) == 0 {
			return nil
		}
		return d.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", profile.ID).Updates(updates).Error
	})
}

// ChangePassword 修改密码（AUTH-06）：密码更新与 token_version 自增在同一事务内完成，
// 事务提交后写 Redis 吊销标记 auth:tv:<uid>，使该用户全部旧会话 0 秒失效。
func (d *ProfileDal) ChangePassword(ctx context.Context, userId int64, newPassword string) error {
	cacheKey := fmt.Sprintf("user:%d:profile", userId)
	return data2.UpdateCacheDal(ctx, d.rdb, cacheKey, func() error {
		newTV, err := d.bumpTokenVersionTx(ctx, userId, func(tx *gorm.DB) error {
			result := tx.Model(&model.User{}).Where("id = ?", userId).Updates(map[string]interface{}{
				"password":      newPassword,
				"token_version": gorm.Expr("token_version + 1"),
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return fmt.Errorf("用户不存在")
			}
			return nil
		})
		if err != nil {
			return err
		}
		d.RevokeUserSessions(ctx, userId, newTV)
		return nil
	})
}

// RevokeUserSessions 在 DB 事务提交后写 Redis 吊销标记 auth:tv:<uid>（TTL 31 天）。
// 失败语义（1B-C2 Lead 裁决）：DB 是事实源，吊销标记写失败时**不回滚业务、不向用户返回错误**，
// 只记录 ERROR 并在 100ms 后重试一次；仍失败按「吊销标记降级」处理并告警。
// 中间件侧 Redis 读失败 fail-closed（直接 401），被吊销会话不会在抖动期复活，故降级可接受；
// 第 3 批统一做巡检/告警。
func (d *ProfileDal) RevokeUserSessions(ctx context.Context, userID int64, tokenVersion int) {
	revoke := func() error { return auth.RevokeUserSessions(ctx, d.rdb, userID, tokenVersion) }
	if err := revoke(); err == nil {
		return
	} else {
		log.Errorf("auth revoke: write marker failed userID=%d tokenVersion=%d err=%v; retry in 100ms", userID, tokenVersion, err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := revoke(); err != nil {
		log.Errorf("auth revoke: DEGRADED, marker not written userID=%d tokenVersion=%d err=%v (DB committed, request keeps success)", userID, tokenVersion, err)
	}
}

// bumpTokenVersionTx 在同一事务内执行 update 后读取最新 token_version。
func (d *ProfileDal) bumpTokenVersionTx(ctx context.Context, userId int64, update func(tx *gorm.DB) error) (int, error) {
	var newTV int
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := update(tx); err != nil {
			return err
		}
		return tx.Model(&model.User{}).Where("id = ?", userId).Pluck("token_version", &newTV).Error
	})
	if err != nil {
		return 0, err
	}
	return newTV, nil
}

// MarkUserDeleted 在调用方事务内把 token_version 置为 -1（删号秒级吊销，AUTH-06）。
func (d *ProfileDal) MarkUserDeleted(tx *gorm.DB, userId int64) error {
	return tx.Model(&model.User{}).Where("id = ?", userId).Update("token_version", -1).Error
}

func (d *ProfileDal) DeleteUser(ctx context.Context, userId int64) error {
	cacheKey := fmt.Sprintf("user:%d:profile", userId)
	return data2.UpdateCacheDal(ctx, d.rdb, cacheKey, func() error {
		return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var user model.User
			if err := tx.Where("id = ?", userId).First(&user).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("用户不存在")
				}
				return err
			}

			if user.GroupId != 0 {
				var group model.Group
				err := tx.Where("id = ? AND owner_id = ?", user.GroupId, userId).First(&group).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				if err == nil {
					var replacement model.User
					replacementErr := tx.Select("id").
						Where("group_id = ? AND id <> ?", user.GroupId, userId).
						Order("id").
						First(&replacement).Error
					newOwnerId := int64(0)
					if replacementErr != nil && !errors.Is(replacementErr, gorm.ErrRecordNotFound) {
						return replacementErr
					}
					if replacementErr == nil {
						newOwnerId = int64(replacement.ID)
					}
					if err := tx.Model(&model.Group{}).Where("id = ?", user.GroupId).Update("owner_id", newOwnerId).Error; err != nil {
						return err
					}
				}
			}

			if err := tx.Where("inviter_id = ? OR invitee_id = ?", userId, userId).Delete(&model.GroupInvite{}).Error; err != nil {
				return err
			}
			result := tx.Delete(&model.User{}, userId)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return fmt.Errorf("用户不存在")
			}
			return nil
		})
	})
}

// GetList 分页查询用户列表（DATA-09）。
// 注意 GORM 列名必须是 snake_case：group_id / role_id（原实现写成 groupId / roleId 会直接报列不存在）。
// pageSize 限定在 [1,100]，Find 之后立刻判错，避免把错误吞掉后返回空列表。
func (d *ProfileDal) GetList(ctx context.Context, pageSize, pageNum int64) ([]model.User, int64, error) {
	if pageSize < 1 {
		pageSize = 1
	}
	if pageSize > 100 {
		pageSize = 100
	}
	if pageNum < 1 {
		pageNum = 1
	}
	var list []model.User
	if err := d.db.WithContext(ctx).
		Select("id", "username", "name", "group_id", "avatar", "role_id").
		Order("id").
		Limit(int(pageSize)).
		Offset(int((pageNum - 1) * pageSize)).
		Find(&list).Error; err != nil {
		return nil, 0, fmt.Errorf("查询用户列表失败: %w", err)
	}
	var total int64
	if err := d.db.WithContext(ctx).Model(&model.User{}).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("查询用户总数失败: %w", err)
	}
	return list, total, nil
}

func (d *ProfileDal) MoveGroup(ctx context.Context, userId uint64, groupId int64) error {
	result := d.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", userId).Update("group_id", groupId)
	if result.Error != nil {
		return fmt.Errorf("移动用户组失败: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("用户不存在")
	}
	return nil
}

// SetEmailEnabled 设置用户邮件发送开关
func (d *ProfileDal) SetEmailEnabled(ctx context.Context, userId int64, enabled bool) error {
	cacheKey := fmt.Sprintf("user:%d:profile", userId)
	return data2.UpdateCacheDal(ctx, d.rdb, cacheKey, func() error {
		return d.db.Model(&model.User{}).Where("id = ?", userId).Update("email_enabled", enabled).Error
	})
}

// GetEmailEnabled 获取用户邮件发送开关
func (d *ProfileDal) GetEmailEnabled(ctx context.Context, userId int64) (bool, error) {
	var user model.User
	err := d.db.Select("email_enabled").Where("id = ?", userId).First(&user).Error
	if err != nil {
		return true, err
	}
	return user.EmailEnabled, nil
}

// GetUserIdsByGroup 根据组ID获取用户ID列表
func (d *ProfileDal) GetUserIdsByGroup(ctx context.Context, groupId int64) ([]int64, error) {
	var ids []int64
	err := d.db.Model(&model.User{}).
		Where("group_id = ?", groupId).
		Pluck("id", &ids).Error
	return ids, err
}

// UserProfile 用户简要信息（供批量查询用）
type UserProfile struct {
	ID       uint
	Username string
	Name     string
	Avatar   string
	GroupId  int64
}

// GetByIds 批量获取用户简要信息
func (d *ProfileDal) GetByIds(ctx context.Context, userIds []int64) ([]UserProfile, error) {
	var profiles []UserProfile
	err := d.db.Model(&model.User{}).
		Select("id, username, name, avatar, group_id").
		Where("id IN ?", userIds).
		Find(&profiles).Error
	return profiles, err
}

// SetRoleId 设置用户角色ID（AUTH-06）：role_id 与 token_version 同事务更新，
// 事务提交后写 Redis 吊销标记，角色变更后旧会话 0 秒失效。
func (d *ProfileDal) SetRoleId(ctx context.Context, userId int64, roleId int) error {
	cacheKey := fmt.Sprintf("user:%d:profile", userId)
	return data2.UpdateCacheDal(ctx, d.rdb, cacheKey, func() error {
		newTV, err := d.bumpTokenVersionTx(ctx, userId, func(tx *gorm.DB) error {
			result := tx.Model(&model.User{}).Where("id = ?", userId).Updates(map[string]interface{}{
				"role_id":       roleId,
				"token_version": gorm.Expr("token_version + 1"),
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return fmt.Errorf("用户不存在")
			}
			return nil
		})
		if err != nil {
			return err
		}
		return auth.RevokeUserSessions(ctx, d.rdb, userId, newTV)
	})
}
