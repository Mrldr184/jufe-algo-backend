// Package session 提供单体唯一的服务端会话管理器（Redis 存储 + HttpOnly Cookie 令牌）。
//
// 路线 A（1B）：登录态不再由前端保存 JWT，而是由 scs 生成随机会话令牌并以
// HttpOnly + Secure + SameSite=Lax 的 Cookie 下发，服务端数据落在 Redis。
// 这样浏览器 JS 无法读取令牌，XSS 也偷不到登录态；吊销通过 token_version 秒级生效。
package session

import (
	nethttp "net/http"
	"os"
	"strings"
	"time"

	"github.com/alexedwards/scs/goredisstore"
	"github.com/alexedwards/scs/v2"
	"github.com/redis/go-redis/v9"
)

// 会话数据键名：登录成功时写入，鉴权中间件与业务服务读取。
const (
	// KeyUserID 用户 ID（int64）。
	KeyUserID = "userId"
	// KeyUsername 用户名。
	KeyUsername = "username"
	// KeyName 姓名（展示用，允许为空）。
	KeyName = "name"
	// KeyRoleID 角色 ID：0=普通用户 1=教练(教师) 2=管理员。
	KeyRoleID = "roleId"
	// KeyTokenVersion 登录时的 users.token_version 快照，用于吊销比对。
	KeyTokenVersion = "tv"
)

// 会话与 Cookie 固定参数（与 docs/06 §3B.1 一致）。
const (
	// CookieName 会话 Cookie 名。
	CookieName = "juxfe_sid"
	// RedisKeyPrefix 会话数据在 Redis 中的键前缀，避免与统计缓存等键冲突。
	RedisKeyPrefix = "auth:sess:"
	// Lifetime 会话绝对有效期 30 天。
	Lifetime = 30 * 24 * time.Hour
	// IdleTimeout 空闲滑动有效期 7 天；已登录请求会刷新 TTL。
	IdleTimeout = 7 * 24 * time.Hour
	// CookieSecureEnv 控制 Cookie 是否只在 HTTPS 下发送的环境变量名。
	// 生产默认 true；仅本地 HTTP 联调时显式设为 false。
	CookieSecureEnv = "SESSION_COOKIE_SECURE"
)

// NewSessionManager 构造单体唯一的 *scs.SessionManager。
//
// 存储使用官方 goredisstore（不手写适配器），前缀 auth:sess: 明确隔离；
// 超时由共享的 go-redis 客户端统一控制。Cookie 固定 HttpOnly、Path=/、
// SameSite=Lax、Persist=true，Secure 由 SESSION_COOKIE_SECURE 控制（默认 true）。
func NewSessionManager(rdb *redis.Client) *scs.SessionManager {
	sm := scs.New()
	sm.Store = goredisstore.NewWithPrefix(rdb, RedisKeyPrefix)
	sm.Lifetime = Lifetime
	sm.IdleTimeout = IdleTimeout
	sm.Cookie.Name = CookieName
	sm.Cookie.HttpOnly = true
	sm.Cookie.Path = "/"
	sm.Cookie.Persist = true
	sm.Cookie.SameSite = nethttp.SameSiteLaxMode
	sm.Cookie.Secure = CookieSecureFromEnv()
	return sm
}

// CookieSecureFromEnv 解析 SESSION_COOKIE_SECURE：只有显式 "false" 才关闭，
// 未配置或其它取值一律开启（生产 HTTPS 默认安全）。
func CookieSecureFromEnv() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(CookieSecureEnv)), "false")
}
