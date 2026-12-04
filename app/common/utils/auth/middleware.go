package auth

// 本文件是单体唯一 HTTP Server 的会话鉴权中间件与会话吊销工具（docs/06 §3B.1 §3B.4）。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cwxu-algo/app/common/utils/session"

	"github.com/alexedwards/scs/v2"
	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware"
	"github.com/redis/go-redis/v9"
)

// 全站鉴权白名单使用的 operation 名（与代码生成器生成的 operation 常量保持一致）。
const (
	// OperationLogin 登录。
	OperationLogin = "/api.user.v1.Auth/Login"
	// OperationRegister 注册。
	OperationRegister = "/api.user.v1.Auth/Register"
	// OperationLogout 登出（幂等清 Cookie，允许匿名调用）。
	OperationLogout = "/api.user.v1.Auth/Logout"
	// OperationMe 当前登录用户信息（必须登录）。
	OperationMe = "/api.user.v1.Auth/Me"
	// OperationClaimRegister 学生认领注册（公开接口，进登录白名单；手写路由）。
	OperationClaimRegister = "/api.user.v1.Auth/ClaimRegister"

	// OperationPluginToken 插件 device_token 换取（无 Cookie；登录白名单 + CSRF 精确豁免）。
	OperationPluginToken = "/api.user.v1.LuoguPlugin/Token"
	// OperationPluginClaimCode 按 state 领取授权码的兜底接口（无 Cookie；GET 安全方法，无需 CSRF bypass）。
	OperationPluginClaimCode = "/api.user.v1.LuoguPlugin/ClaimCode"
	// OperationClientSyncStart 插件同步会话开始（无 Cookie，B3 接线；先占位进白名单）。
	OperationClientSyncStart = "/api.core.v1.Spider/ClientSyncStart"
	// OperationClientSyncStatus 插件同步状态查询（无 Cookie，B3 接线；先占位进白名单）。
	OperationClientSyncStatus = "/api.core.v1.Spider/ClientSyncStatus"
	// OperationClientSyncPage 插件同步分页上传（无 Cookie，B3 接线；先占位进白名单）。
	OperationClientSyncPage = "/api.core.v1.Spider/ClientSyncPage"
)

// 会话吊销参数。
const (
	// TokenVersionKeyPrefix Redis 吊销版本键前缀，完整键为 auth:tv:<uid>。
	TokenVersionKeyPrefix = "auth:tv:"
	// TokenVersionTTL 吊销版本键保留 31 天，覆盖 30 天会话绝对有效期。
	TokenVersionTTL = 31 * 24 * time.Hour
	// RevokedTokenVersion 用户被删除时写入的版本号：任何会话都比它大，全部失效。
	RevokedTokenVersion int64 = -1
)

// ErrNilRedisClient 表示吊销所需的 Redis 客户端缺失。
var ErrNilRedisClient = errors.New("auth: redis client is nil")

// TokenVersionKey 返回用户吊销版本的 Redis 键名 auth:tv:<uid>。
func TokenVersionKey(userID int64) string {
	return fmt.Sprintf("%s%d", TokenVersionKeyPrefix, userID)
}

// RevokeUserSessions 把用户最新 token_version 写入 Redis（TTL 31 天），
// 使该用户所有设备的旧会话在下一次请求时秒级失效。
//
// 调用方约定（见 docs/06 §3B.1）：在 ChangePassword / SetUserRole / DeleteUser 的
// 数据库事务内递增 users.token_version（删除用户置 -1），事务提交成功后调用本函数；
// 传入的 tokenVersion 必须是提交后的最新值（删除用户传 -1）。
func RevokeUserSessions(ctx context.Context, rdb *redis.Client, userID int64, tokenVersion int) error {
	if userID <= 0 {
		return fmt.Errorf("auth: invalid userID %d", userID)
	}
	if rdb == nil {
		return ErrNilRedisClient
	}
	return rdb.Set(ctx, TokenVersionKey(userID), tokenVersion, TokenVersionTTL).Err()
}

// tokenVersionLookup 读取用户当前的吊销版本；found=false 表示该用户从未被吊销。
type tokenVersionLookup func(ctx context.Context, userID int64) (tokenVersion int64, found bool, err error)

// SessionAuthMiddleware 返回全站会话鉴权中间件（Kratos Server Middleware）。
//
// 行为：
//   - 会话中没有有效 userId → 401 "请先登录"；
//   - Redis auth:tv:<uid> 存在且（=-1 或 会话 tv < 该值）→ Destroy 会话并 401 "登录已失效"；
//   - 通过 → 把强类型 *Session 写入下游 context（业务用 FromContext 读取）。
//
// 会话本身由 scs.LoadAndSave（HTTP Filter）加载，因此本中间件必须挂在 Filter 之后。
func SessionAuthMiddleware(sm *scs.SessionManager, rdb *redis.Client) middleware.Middleware {
	return sessionAuthMiddleware(sm, func(ctx context.Context, userID int64) (int64, bool, error) {
		return lookupTokenVersion(ctx, rdb, userID)
	})
}

// sessionAuthMiddleware 是可注入吊销查询的中间件实现，便于单测覆盖吊销矩阵。
func sessionAuthMiddleware(sm *scs.SessionManager, lookup tokenVersionLookup) middleware.Middleware {
	return func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, req any) (any, error) {
			sess, err := sessionFrom(ctx, sm)
			if err != nil {
				return nil, err
			}
			cachedTV, found, lookupErr := lookup(ctx, sess.UserID)
			if lookupErr != nil {
				// 无法确认吊销状态时拒绝放行（fail-closed），避免被吊销的会话在 Redis 抖动期间复活。
				log.Errorf("auth: 读取会话吊销状态失败 userID=%d err=%v", sess.UserID, lookupErr)
				return nil, kerrors.Unauthorized("登录状态校验失败", "请重新登录")
			}
			if found && (cachedTV == RevokedTokenVersion || int64(sess.TokenVersion) < cachedTV) {
				if destroyErr := sm.Destroy(ctx); destroyErr != nil {
					log.Errorf("auth: 销毁失效会话失败 userID=%d err=%v", sess.UserID, destroyErr)
				}
				return nil, kerrors.Unauthorized("登录已失效", "请重新登录")
			}
			return next(WithSession(ctx, sess), req)
		}
	}
}

// sessionFrom 从 scs 会话数据构造强类型 *Session；未登录返回 401。
func sessionFrom(ctx context.Context, sm *scs.SessionManager) (*Session, error) {
	unauthorized := kerrors.Unauthorized("未登录", "请先登录")
	if ctx == nil || sm == nil {
		return nil, unauthorized
	}
	userID := sm.GetInt64(ctx, session.KeyUserID)
	if userID <= 0 {
		return nil, unauthorized
	}
	return &Session{
		UserID:       userID,
		Username:     sm.GetString(ctx, session.KeyUsername),
		Name:         sm.GetString(ctx, session.KeyName),
		RoleID:       sm.GetInt(ctx, session.KeyRoleID),
		TokenVersion: sm.GetInt(ctx, session.KeyTokenVersion),
	}, nil
}

// lookupTokenVersion 读取 Redis auth:tv:<uid>；键不存在表示该用户从未被吊销。
func lookupTokenVersion(ctx context.Context, rdb *redis.Client, userID int64) (int64, bool, error) {
	if rdb == nil {
		return 0, false, ErrNilRedisClient
	}
	value, err := rdb.Get(ctx, TokenVersionKey(userID)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return value, true, nil
}
