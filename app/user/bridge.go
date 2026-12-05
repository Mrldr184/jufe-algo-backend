package user

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/permission"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/data/model"
	"jufe-algo/app/user/internal/service"

	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// 编译期断言：userBridge 必须实现 contracts.UserBridge（新增契约方法时这里会先报错）。
var _ contracts.UserBridge = (*userBridge)(nil)

// userBridge 是 contracts.UserBridge 的进程内实现，直接读本模块自己的 users 表与
// plugin_authorizations 表。它不依赖任何 core_data 表，也不做网络调用。
type userBridge struct {
	db            *gorm.DB
	pluginAuthDal *dal.PluginAuthorizationDal
}

func newUserBridge(db *gorm.DB, pluginAuthDal *dal.PluginAuthorizationDal) *userBridge {
	return &userBridge{db: db, pluginAuthDal: pluginAuthDal}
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
		Select("id, username, name, avatar, email, role_id, email_enabled").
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
		Select("id, username, name, avatar, email, role_id, email_enabled").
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

// ValidatePluginToken 校验插件 device_token：scope → 存在性 → 撤销（DB + Redis）→
// 90 天有效期 → 风险协议版本，全部通过后更新 last_used_at 并返回授权快照。
// 任何一步失败都 fail-closed；Redis 不可用也拒绝（避免被撤销 token 在抖动期复活）。
func (b *userBridge) ValidatePluginToken(ctx context.Context, token, scope string) (*contracts.PluginTokenInfo, error) {
	token = strings.TrimSpace(token)
	if token == "" || b == nil || b.pluginAuthDal == nil {
		return nil, contracts.ErrPluginTokenInvalid
	}
	if scope != service.PluginScope {
		return nil, contracts.ErrPluginTokenScope
	}
	row, err := b.pluginAuthDal.GetByTokenHash(ctx, service.HashPluginToken(token))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, contracts.ErrPluginTokenInvalid
		}
		return nil, err
	}
	revokedInRedis, err := b.pluginAuthDal.IsRevoked(ctx, uint64(row.ID))
	if err != nil {
		log.Errorf("plugin token validate: 查询 Redis 撤销标记失败 authorizationID=%d err=%v", row.ID, err)
		return nil, fmt.Errorf("device token 撤销状态校验失败: %w", err)
	}
	now := time.Now().UTC()
	if err := checkPluginAuthorizationState(row, now, revokedInRedis); err != nil {
		return nil, err
	}
	// 兜底（spec §3.2）：教师（role3）没有 OJ，任何已存在的授权也必须 fail-closed 拒绝。
	var user model.User
	if err := b.db.WithContext(ctx).Select("id", "role_id").Where("id = ?", row.UserID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, contracts.ErrPluginTokenInvalid
		}
		return nil, err
	}
	if user.RoleID == permission.RoleTeacher {
		log.Errorf("plugin token validate: 教师账号不允许同步 OJ userID=%d", row.UserID)
		return nil, contracts.ErrPluginTokenInvalid
	}
	if err := b.pluginAuthDal.TouchLastUsed(ctx, row.ID, now); err != nil {
		// last_used_at 只是展示信息，写失败不影响本次同步（不改 fail-closed 语义）。
		log.Errorf("plugin token validate: 更新 last_used_at 失败 authorizationID=%d err=%v", row.ID, err)
	}
	return &contracts.PluginTokenInfo{
		UserID:          row.UserID,
		RoleID:          user.RoleID,
		AuthorizationID: int64(row.ID),
		Platform:        service.PluginPlatform(row.Provider),
		OjUID:           row.OjUID,
		ClientKind:      row.ClientKind,
		ClientVersion:   row.ClientVersion,
		ExpiresAt:       row.ExpiresAt,
	}, nil
}

// checkPluginAuthorizationState 是 Validate 的纯函数状态判定，便于不依赖 DB/Redis 的单测。
// 顺序与 goalgo 实现一致：撤销（DB）→ 撤销（Redis）→ 过期 → 风险协议版本。
func checkPluginAuthorizationState(row *model.PluginAuthorization, now time.Time, revokedInRedis bool) error {
	if row == nil {
		return contracts.ErrPluginTokenInvalid
	}
	if row.RevokedAt != nil {
		return contracts.ErrPluginTokenRevoked
	}
	if revokedInRedis {
		return contracts.ErrPluginTokenRevoked
	}
	if !now.Before(row.ExpiresAt) {
		return contracts.ErrPluginTokenExpired
	}
	if row.RiskVersion != service.PluginRiskVersion {
		return contracts.ErrPluginTokenRiskReaccept
	}
	return nil
}

func toUserBrief(user model.User) contracts.UserBrief {
	return contracts.UserBrief{
		UserID:       int64(user.ID),
		Username:     user.Username,
		Name:         user.Name,
		Avatar:       user.Avatar,
		Email:        user.Email,
		RoleID:       user.RoleID,
		EmailEnabled: user.EmailEnabled,
	}
}
