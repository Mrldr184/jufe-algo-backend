package dal

import (
	"context"
	"fmt"
	"time"

	userData "jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/model"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// PluginAuthorizationDal 是 0005 plugin_authorizations 表的数据访问层。
// DB 是事实源；Redis 只存撤销标记与授权码（授权码读写在 service 侧），
// Validate 热路径先查 DB 的 revoked_at，再用 Redis 标记做快速短路。
const (
	pluginProviderLuoGu = "luogu"
	pluginProviderQOJ   = "qoj"
)

type PluginAuthorizationDal struct {
	db  *gorm.DB
	rdb *redis.Client
}

// NewPluginAuthorizationDal 构造插件授权 DAL。
func NewPluginAuthorizationDal(d *userData.Data) *PluginAuthorizationDal {
	return &PluginAuthorizationDal{db: d.DB, rdb: d.RDB}
}

// Create 插入一条设备授权（只存 token_hash）。
func (d *PluginAuthorizationDal) Create(ctx context.Context, row *model.PluginAuthorization) error {
	return d.db.WithContext(ctx).Create(row).Error
}

// GetByTokenHash 按 token_hash 精确查授权；不存在时返回 gorm.ErrRecordNotFound。
func (d *PluginAuthorizationDal) GetByTokenHash(ctx context.Context, tokenHash string) (*model.PluginAuthorization, error) {
	var row model.PluginAuthorization
	if err := d.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// UserExists 校验授权所属用户是否仍存在（软删用户不在结果里）。
func (d *PluginAuthorizationDal) UserExists(ctx context.Context, userID int64) (bool, error) {
	var count int64
	if err := d.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", userID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ListByUser 返回本人全部插件授权（洛谷/QOJ），最新在前。
func (d *PluginAuthorizationDal) ListByUser(ctx context.Context, userID int64) ([]model.PluginAuthorization, error) {
	var rows []model.PluginAuthorization
	err := d.db.WithContext(ctx).
		Where("user_id = ? AND provider IN ?", userID, []string{pluginProviderLuoGu, pluginProviderQOJ}).
		Order("id DESC").
		Find(&rows).Error
	return rows, err
}

// TouchLastUsed 更新最近使用时间（同步热路径，best-effort）。
func (d *PluginAuthorizationDal) TouchLastUsed(ctx context.Context, id uint, now time.Time) error {
	return d.db.WithContext(ctx).Model(&model.PluginAuthorization{}).
		Where("id = ?", id).Update("last_used_at", now).Error
}

// PluginAuthorizationAdminFilter 是后台授权列表的过滤条件。
type PluginAuthorizationAdminFilter struct {
	PageNum  int
	PageSize int
	Keyword  string
	Status   string // active / expired / revoked / 空=全部
	Provider string // luogu / qoj / 空=全部
}

// PluginAuthorizationAdminRow 是后台列表行（授权 + 用户展示信息）。
type PluginAuthorizationAdminRow struct {
	model.PluginAuthorization
	Username string `gorm:"column:username"`
	Name     string `gorm:"column:name"`
}

// AdminList 分页查询后台授权列表；只返回洛谷/QOJ 授权。
func (d *PluginAuthorizationDal) AdminList(ctx context.Context, filter PluginAuthorizationAdminFilter) ([]PluginAuthorizationAdminRow, int64, error) {
	now := time.Now().UTC()
	query := d.db.WithContext(ctx).
		Table("plugin_authorizations pa").
		Joins("JOIN users u ON u.id = pa.user_id").
		Where("pa.provider IN ?", []string{pluginProviderLuoGu, pluginProviderQOJ})
	if filter.Keyword != "" {
		like := "%" + filter.Keyword + "%"
		query = query.Where(
			"u.username ILIKE ? OR u.name ILIKE ? OR pa.oj_uid ILIKE ? OR pa.client_version ILIKE ?",
			like, like, like, like,
		)
	}
	if filter.Provider != "" {
		query = query.Where("pa.provider = ?", filter.Provider)
	}
	switch filter.Status {
	case "active":
		query = query.Where("pa.revoked_at IS NULL AND pa.expires_at > ?", now)
	case "expired":
		query = query.Where("pa.revoked_at IS NULL AND pa.expires_at <= ?", now)
	case "revoked":
		query = query.Where("pa.revoked_at IS NOT NULL")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计插件授权失败: %w", err)
	}
	pageNum, pageSize := filter.PageNum, filter.PageSize
	if pageNum < 1 {
		pageNum = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	var rows []PluginAuthorizationAdminRow
	if err := query.
		Select("pa.*, u.username, u.name").
		Order("pa.id DESC").
		Offset((pageNum - 1) * pageSize).
		Limit(pageSize).
		Scan(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("查询插件授权失败: %w", err)
	}
	return rows, total, nil
}

// RevokeOwn 撤销本人授权（单条或全部），返回本次实际被撤销的行。
// 只处理 revoked_at IS NULL 的行；DB 提交后由 service 写 Redis 撤销标记。
func (d *PluginAuthorizationDal) RevokeOwn(ctx context.Context, userID, authorizationID int64, all bool, now time.Time) ([]model.PluginAuthorization, error) {
	var revoked []model.PluginAuthorization
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Where("user_id = ? AND provider IN ? AND revoked_at IS NULL", userID, []string{pluginProviderLuoGu, pluginProviderQOJ})
		if !all {
			query = query.Where("id = ?", authorizationID)
		}
		if err := query.Find(&revoked).Error; err != nil {
			return err
		}
		if len(revoked) == 0 {
			return nil
		}
		ids := make([]uint, 0, len(revoked))
		for i := range revoked {
			ids = append(ids, revoked[i].ID)
		}
		return tx.Model(&model.PluginAuthorization{}).Where("id IN ?", ids).Update("revoked_at", now).Error
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

// PluginRevokedKeyPrefix 是撤销标记的 Redis 键前缀（授权码键在 service 侧定义）。
const PluginRevokedKeyPrefix = "luogu:plugin:authorization:revoked:"

// PluginRevokedKey 返回某授权的 Redis 撤销标记键。
func PluginRevokedKey(id uint64) string {
	return fmt.Sprintf("%s%d", PluginRevokedKeyPrefix, id)
}

// MarkRevoked 为已撤销授权写 Redis 标记，TTL = max(剩余有效期, minTTL)。
// DB 已提交且 Validate 会先查 revoked_at，因此本函数失败只降级为少一层快速短路。
func (d *PluginAuthorizationDal) MarkRevoked(ctx context.Context, rows []model.PluginAuthorization, now time.Time, minTTL time.Duration) error {
	if len(rows) == 0 {
		return nil
	}
	pipe := d.rdb.Pipeline()
	for i := range rows {
		ttl := rows[i].ExpiresAt.Sub(now)
		if ttl < minTTL {
			ttl = minTTL
		}
		pipe.Set(ctx, PluginRevokedKey(uint64(rows[i].ID)), now.Unix(), ttl)
	}
	_, err := pipe.Exec(ctx)
	return err
}

// IsRevoked 查询 Redis 撤销标记（Redis 不可用时由调用方 fail-closed）。
func (d *PluginAuthorizationDal) IsRevoked(ctx context.Context, id uint64) (bool, error) {
	n, err := d.rdb.Exists(ctx, PluginRevokedKey(id)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
