package user

// 初始管理员引导（spec §6.3 / 决策 R24）：deploy/.env 提供 BOOTSTRAP_ADMIN_USERNAME /
// BOOTSTRAP_ADMIN_PASSWORD，启动时若库内还没有 role2 账号则创建（role2）。
// 密码链路与网页登录/注册保持一致：env 里是「网页上要输入的明文密码」，服务端先做一次
// SHA-256 再 bcrypt 存储；前端登录同样先 SHA-256 后提交，因此三处口径必须一致。
// 幂等：已存在任一管理员即跳过；用户名已被占用也跳过（绝不覆盖既有账号）。
// 日志只打印用户名，绝不打印密码。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/user/internal/data/model"

	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// bootstrapPasswordHashCost 与 service.passwordHashCost 保持一致（bcrypt cost=12）。
const bootstrapPasswordHashCost = 12

// bootstrapMaxUsernameLen 与 users.username VARCHAR(64) 对齐（启动入口也做长度校验，超长直接报错）。
const bootstrapMaxUsernameLen = 64

// normalizeBootstrapAdminInput 清洗环境变量输入；任一为空即视为禁用引导（返回 ok=false）。
func normalizeBootstrapAdminInput(username, password string) (string, string, bool) {
	username = strings.TrimSpace(username)
	password = strings.TrimSpace(password)
	if username == "" || password == "" {
		return "", "", false
	}
	return username, password, true
}

// EnsureBootstrapAdmin 幂等创建初始管理员：
//   - 两个环境变量任一为空 → 直接跳过（不报错）；
//   - 库内已有管理员（role_id=2 且未删除）→ 跳过并打印日志；
//   - 用户名已被占用 → 跳过并打印警告（不覆盖既有账号）。
func EnsureBootstrapAdmin(ctx context.Context, db *gorm.DB, username, password string, logger log.Logger) error {
	if db == nil {
		return fmt.Errorf("bootstrap admin: 数据库未初始化")
	}
	username, password, ok := normalizeBootstrapAdminInput(username, password)
	if !ok {
		log.Info("bootstrap admin: BOOTSTRAP_ADMIN_USERNAME/PASSWORD 未配置，跳过初始管理员创建")
		return nil
	}
	if len([]rune(username)) > bootstrapMaxUsernameLen {
		return fmt.Errorf("bootstrap admin: BOOTSTRAP_ADMIN_USERNAME 超过 %d 个字符（users.username varchar(64)）", bootstrapMaxUsernameLen)
	}
	if logger != nil {
		logger.Log(log.LevelInfo, "msg", "bootstrap admin: 检查初始管理员", "username", username)
	}
	var adminCount int64
	if err := db.WithContext(ctx).Model(&model.User{}).Where("role_id = ?", permission.RoleAdmin).Count(&adminCount).Error; err != nil {
		return fmt.Errorf("bootstrap admin: 统计管理员失败: %w", err)
	}
	if adminCount > 0 {
		log.Infof("bootstrap admin: 已存在 %d 个管理员，跳过创建", adminCount)
		return nil
	}
	var sameName int64
	if err := db.WithContext(ctx).Model(&model.User{}).Where("LOWER(username) = LOWER(?)", username).Count(&sameName).Error; err != nil {
		return fmt.Errorf("bootstrap admin: 校验用户名失败: %w", err)
	}
	if sameName > 0 {
		log.Warnf("bootstrap admin: 用户名 %s 已被占用且库内无管理员，请人工处理", username)
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(bootstrapAdminLoginPassword(password)), bootstrapPasswordHashCost)
	if err != nil {
		return fmt.Errorf("bootstrap admin: 密码加密失败: %w", err)
	}
	admin := &model.User{
		Username: username,
		Password: string(hash),
		Name:     "初始管理员",
		RoleID:   permission.RoleAdmin,
		Status:   "active",
	}
	if err := db.WithContext(ctx).Create(admin).Error; err != nil {
		// 并发启动兜底：唯一索引命中时视为另一实例已创建，按成功处理。
		if isDuplicateUsernameError(err) {
			log.Info("bootstrap admin: 用户名唯一索引命中，视为已创建")
			return nil
		}
		return fmt.Errorf("bootstrap admin: 创建管理员失败: %w", err)
	}
	log.Infof("bootstrap admin: 已创建初始管理员 username=%s", username)
	return nil
}

// bootstrapAdminLoginPassword 把 env 里的网页明文密码转换成与前端登录一致的 SHA-256 hex。
// 前端在提交登录/注册前会做同样的 SHA-256；服务端随后统一 bcrypt。
func bootstrapAdminLoginPassword(password string) string {
	sum := sha256.Sum256([]byte(password))
	return hex.EncodeToString(sum[:])
}

func isDuplicateUsernameError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") || strings.Contains(msg, "unique constraint")
}
