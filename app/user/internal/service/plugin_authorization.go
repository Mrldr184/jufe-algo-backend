package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	authutil "cwxu-algo/app/common/utils/auth"
	userData "cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/dal"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

// 阶段 2 插件授权协议常量。
//
// 版本说明（必须三处一致）：服务端 PluginRiskVersion、前端授权页 risk_version、
// 油猴脚本 RISK_VERSION。改风险文案时必须同步改这三处，否则用户会被要求重新授权。
const (
	// PluginRiskVersion 是当前风险协议版本。
	PluginRiskVersion = "2026-12-04-v1"
	// PluginScope 是插件同步唯一授权范围（v5 §6.4.1：scope=oj.sync）。
	PluginScope = "oj.sync"
	// PluginClientKind 是目前唯一允许的客户端类型（油猴脚本）。
	PluginClientKind = "userscript"

	pluginProviderLuoGu = "luogu"
	pluginProviderQOJ   = "qoj"
	pluginPlatformLuoGu = "LuoGu"
	pluginPlatformQOJ   = "QOJ"

	pluginAuthorizationCodeTTL       = 2 * time.Minute
	pluginDeviceTokenTTL             = 90 * 24 * time.Hour
	pluginRevokedMinTTL              = 30 * time.Minute
	pluginAuthorizationCodeKeyPrefix = "luogu:plugin:authorize-code:"
	// B8：授权页 postMessage 可能丢失，按 state 领取授权码的兜底映射（TTL 与授权码一致）。
	pluginAuthorizationCodeByStatePrefix = "luogu:plugin:authorize-code-by-state:"
	pluginClaimStateRatePerSecond        = 2
	pluginClaimIPRatePerSecond           = 10
	pluginClaimRateWindow                = time.Second
	pluginClaimRateMapLimit              = 4096
	pluginTokenRateLimitPerSec           = 20
	pluginTokenRateLimitBurst            = 40
	pluginAdminDefaultPageSize           = 20
	pluginAdminMaxPageSize               = 100
	pluginAuthorizationCodeSize          = 32
)

var (
	// luoguUIDPattern 洛谷 UID 是纯数字（首位非 0）。
	luoguUIDPattern = regexp.MustCompile("^[1-9][0-9]{0,18}$")
	// qojUsernamePattern QOJ 用户名是字母/数字/下划线。
	qojUsernamePattern = regexp.MustCompile("^[A-Za-z0-9_]{1,64}$")
	// pluginPKCEVerifierPattern RFC 7636：43~128 个 unreserved 字符。
	pluginPKCEVerifierPattern = regexp.MustCompile("^[A-Za-z0-9._~-]{43,128}$")
	// pluginPKCEChallengePattern S256 challenge 是 43 字符 base64url。
	pluginPKCEChallengePattern = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")
	// pluginClaimStatePattern 是 claim-code 兜底接口接受的 state（脚本生成的 43 字符 base64url）。
	pluginClaimStatePattern = regexp.MustCompile("^[A-Za-z0-9_-]{43}$")

	// consumePluginAuthorizationCodeScript 原子 GET+DEL，保证授权码只能成功消费一次。
	consumePluginAuthorizationCodeScript = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then
  redis.call("DEL", KEYS[1])
end
return value
`)

	// claimPluginAuthorizationCodeByStateScript 原子领取按 state 存的授权码（GET+DEL，只能领一次）。
	claimPluginAuthorizationCodeByStateScript = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then
  redis.call("DEL", KEYS[1])
end
return value
`)

	// errPluginAuthorizationCodeNotFound 表示授权码不存在/已过期/已被消费。
	errPluginAuthorizationCodeNotFound = errors.New("plugin authorization code not found")
)

// ClientSyncSessionRevoker 是 user 模块对 core_data 同步会话的窄接口（进程内桥接）：
// 撤销插件授权后终止该用户该平台在途的浏览器同步会话（P1-1）。
// core_data 的 coreBridge 实现该方法；未注入（nil）时撤销只做 DB+Redis 标记。
type ClientSyncSessionRevoker interface {
	RevokeClientSyncSessions(ctx context.Context, userID int64, platform string) error
}

// PluginAuthorizationService 实现洛谷/QOJ 浏览器插件的授权码、设备令牌、设备列表、
// 后台列表与撤销接口。Cookie 会话接口从 context 取强类型 *auth.Session；
// Token 接口不读 Cookie（登录白名单 + CSRF 精确豁免），只认请求体里的 code+PKCE。
type PluginAuthorizationService struct {
	dal       *dal.PluginAuthorizationDal
	rdb       *redis.Client
	now       func() time.Time
	codeStore pluginAuthorizationCodeStore
	// tokenLimiter 是 token 端点的进程内兜底限流（Nginx 侧还有 5r/m 精确 zone）。
	tokenLimiter *rate.Limiter
	// sessionRevoker 在撤销授权后终止在途同步会话（可 nil，best-effort）。
	sessionRevoker ClientSyncSessionRevoker
	// claimLimiter 是 claim-code 兜底接口的进程内防爆破限流（state 2 r/s、IP 10 r/s）。
	claimLimiter *claimCodeRateLimiter
}

// claimCodeWindow 是固定 1 秒窗口内的计数。
type claimCodeWindow struct {
	start time.Time
	count int
}

// claimCodeRateLimiter 是 claim-code 的进程内固定窗口限流（按 state + IP 双维度）。
// 只用于防爆破，不做精确配额；窗口表超过上限时整体重置，避免被随机 state 撑爆内存。
type claimCodeRateLimiter struct {
	mu      sync.Mutex
	windows map[string]claimCodeWindow
}

func newClaimCodeRateLimiter() *claimCodeRateLimiter {
	return &claimCodeRateLimiter{windows: make(map[string]claimCodeWindow)}
}

// allow 在固定窗口内对 key 计数并判断是否未超限。
func (l *claimCodeRateLimiter) allow(key string, limit int, now time.Time) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = make(map[string]claimCodeWindow)
	}
	window := l.windows[key]
	if now.Sub(window.start) >= pluginClaimRateWindow {
		window = claimCodeWindow{start: now}
	}
	window.count++
	if len(l.windows) > pluginClaimRateMapLimit {
		l.windows = make(map[string]claimCodeWindow, 1)
	}
	l.windows[key] = window
	return window.count <= limit
}

// allowClaim 同时检查 state（2 r/s）与客户端 IP（10 r/s）两个维度。
func (l *claimCodeRateLimiter) allowClaim(state, clientIP string, now time.Time) bool {
	return l.allow("state:"+state, pluginClaimStateRatePerSecond, now) &&
		l.allow("ip:"+clientIP, pluginClaimIPRatePerSecond, now)
}

// ClaimAuthorizationCodeReply 是 claim-code 兜底接口的响应（只含授权码）。
type ClaimAuthorizationCodeReply struct {
	Code string `json:"code"`
}

// pluginAuthorizationCodeStore 抽象授权码存储，便于不依赖 Redis 的单测。
type pluginAuthorizationCodeStore interface {
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Consume(ctx context.Context, key string) ([]byte, error)
	// ClaimByState 原子领取按 state 存的授权码（GET+DEL，只能领一次）。
	ClaimByState(ctx context.Context, key string) ([]byte, error)
}

// redisPluginAuthorizationCodeStore 是 Redis 实现。
type redisPluginAuthorizationCodeStore struct {
	rdb *redis.Client
}

func (s redisPluginAuthorizationCodeStore) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return s.rdb.Set(ctx, key, value, ttl).Err()
}

func (s redisPluginAuthorizationCodeStore) Consume(ctx context.Context, key string) ([]byte, error) {
	value, err := consumePluginAuthorizationCodeScript.Run(ctx, s.rdb, []string{key}).Text()
	if errors.Is(err, redis.Nil) || value == "" && err == nil {
		return nil, errPluginAuthorizationCodeNotFound
	}
	if err != nil {
		return nil, err
	}
	return []byte(value), nil
}

func (s redisPluginAuthorizationCodeStore) ClaimByState(ctx context.Context, key string) ([]byte, error) {
	value, err := claimPluginAuthorizationCodeByStateScript.Run(ctx, s.rdb, []string{key}).Text()
	if errors.Is(err, redis.Nil) || value == "" && err == nil {
		return nil, errPluginAuthorizationCodeNotFound
	}
	if err != nil {
		return nil, err
	}
	return []byte(value), nil
}

// NewPluginAuthorizationService 构造插件授权服务。
func NewPluginAuthorizationService(d *userData.Data, sessionRevoker ClientSyncSessionRevoker) *PluginAuthorizationService {
	return &PluginAuthorizationService{
		dal:            dal.NewPluginAuthorizationDal(d),
		rdb:            d.RDB,
		now:            func() time.Time { return time.Now().UTC() },
		codeStore:      redisPluginAuthorizationCodeStore{rdb: d.RDB},
		tokenLimiter:   rate.NewLimiter(rate.Limit(pluginTokenRateLimitPerSec), pluginTokenRateLimitBurst),
		sessionRevoker: sessionRevoker,
		claimLimiter:   newClaimCodeRateLimiter(),
	}
}

// ------------------------------------------------------------------ 入参/出参

// AuthorizeCodeRequest 是 POST /v1/user/plugin/luogu/authorize-code 的入参（Cookie 会话）。
// JSON 字段与 goalgo 脚本的 proto JSON 命名保持一致（camelCase）。
type AuthorizeCodeRequest struct {
	Platform            string `json:"platform" form:"platform"`
	OjUID               string `json:"ojUid" form:"ojUid"`
	ClientKind          string `json:"clientKind" form:"clientKind"`
	ClientVersion       string `json:"clientVersion" form:"clientVersion"`
	CodeChallenge       string `json:"codeChallenge" form:"codeChallenge"`
	CodeChallengeMethod string `json:"codeChallengeMethod" form:"codeChallengeMethod"`
	State               string `json:"state" form:"state"`
	RiskAccepted        bool   `json:"riskAccepted" form:"riskAccepted"`
	RiskVersion         string `json:"riskVersion" form:"riskVersion"`
	Scope               string `json:"scope" form:"scope"`
}

// AuthorizeCodeReply 出参：授权码只在这里出现一次，TTL 2 分钟。
type AuthorizeCodeReply struct {
	Code      string `json:"code"`
	State     string `json:"state"`
	ExpiresAt int64  `json:"expiresAt"`
	Scope     string `json:"scope"`
}

// TokenRequest 是 POST /v1/user/plugin/luogu/token 的入参（无 Cookie）。
type TokenRequest struct {
	Code     string `json:"code" form:"code"`
	Verifier string `json:"verifier" form:"verifier"`
	State    string `json:"state" form:"state"`
	Scope    string `json:"scope" form:"scope"`
}

// TokenReply 出参：deviceToken 明文只返回一次，服务端只存 sha256 哈希。
type TokenReply struct {
	DeviceToken     string `json:"deviceToken"`
	AuthorizationID uint64 `json:"authorizationId"`
	ExpiresAt       int64  `json:"expiresAt"`
	Scope           string `json:"scope"`
}

// PluginAuthorizationItem 是本人设备列表项。
type PluginAuthorizationItem struct {
	ID            uint64 `json:"id"`
	Provider      string `json:"provider"`
	Platform      string `json:"platform"`
	OjUID         string `json:"ojUid"`
	ClientKind    string `json:"clientKind"`
	ClientVersion string `json:"clientVersion"`
	RiskVersion   string `json:"riskVersion"`
	Scope         string `json:"scope"`
	AcceptedAt    int64  `json:"acceptedAt"`
	ExpiresAt     int64  `json:"expiresAt"`
	CreatedAt     int64  `json:"createdAt"`
	LastUsedAt    *int64 `json:"lastUsedAt,omitempty"`
	RevokedAt     *int64 `json:"revokedAt,omitempty"`
}

// ListAuthorizationsReply 是本人设备列表出参（形状与 goalgo proto JSON 一致）。
type ListAuthorizationsReply struct {
	Authorizations []PluginAuthorizationItem `json:"authorizations"`
}

// AdminListAuthorizationsRequest 是后台授权列表入参。
type AdminListAuthorizationsRequest struct {
	PageNum  int64  `json:"pageNum" form:"pageNum"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	Status   string `json:"status" form:"status"`
	Platform string `json:"platform" form:"platform"`
}

// AdminPluginAuthorizationItem 是后台列表项（含用户展示信息与计算出的状态）。
type AdminPluginAuthorizationItem struct {
	PluginAuthorizationItem
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Status   string `json:"status"`
}

// AdminListAuthorizationsReply 是后台列表出参。
type AdminListAuthorizationsReply struct {
	List     []AdminPluginAuthorizationItem `json:"list"`
	Total    int64                          `json:"total"`
	PageNum  int64                          `json:"pageNum"`
	PageSize int64                          `json:"pageSize"`
}

// RevokeRequest 是撤销入参：authorizationId 与 all 二选一。
type RevokeRequest struct {
	AuthorizationID int64 `json:"authorizationId" form:"authorizationId"`
	All             bool  `json:"all" form:"all"`
}

// RevokeReply 是撤销出参。
type RevokeReply struct {
	RevokedCount int `json:"revokedCount"`
}

// pluginError 构造统一业务错误（Kratos JSON：{code, reason, message}）。
func pluginError(status int, reason, message string) error {
	return kerrors.New(status, reason, message)
}

// ---------------------------------------------------------------- 协议辅助

// HashPluginToken 返回 "sha256:" + hex(sha256(token))，与 0005 迁移的 token_hash 格式一致。
func HashPluginToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// PluginPlatform 把 provider（luogu/qoj）转成平台名（LuoGu/QOJ）。
func PluginPlatform(provider string) string {
	if provider == pluginProviderQOJ {
		return pluginPlatformQOJ
	}
	return pluginPlatformLuoGu
}

func pluginProvider(platform string) string {
	if platform == pluginPlatformQOJ {
		return pluginProviderQOJ
	}
	return pluginProviderLuoGu
}

// normalizePluginPlatform 归一化平台名；空值按洛谷处理（脚本默认洛谷）。
func normalizePluginPlatform(value string) (string, error) {
	switch strings.TrimSpace(value) {
	case "", pluginPlatformLuoGu, pluginProviderLuoGu:
		return pluginPlatformLuoGu, nil
	case pluginPlatformQOJ, pluginProviderQOJ:
		return pluginPlatformQOJ, nil
	default:
		return "", pluginError(http.StatusBadRequest, "INVALID_PLATFORM", "平台无效")
	}
}

// randomPluginSecret 生成 32 字节随机数的 base64url 编码（43 字符）。
func randomPluginSecret() (string, error) {
	secret := make([]byte, pluginAuthorizationCodeSize)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

// pluginAuthorizationCodeKey 返回授权码的 Redis 键（只存哈希，不落明文键）。
func pluginAuthorizationCodeKey(code string) string {
	sum := sha256.Sum256([]byte(code))
	return pluginAuthorizationCodeKeyPrefix + hex.EncodeToString(sum[:])
}

// pluginAuthorizationCodeByStateKey 返回 state → 授权码 的兜底映射键（B8）。
func pluginAuthorizationCodeByStateKey(state string) string {
	return pluginAuthorizationCodeByStatePrefix + state
}

// validatePluginPKCEChallenge 校验 S256 challenge：43 字符 base64url 且解码后 32 字节。
func validatePluginPKCEChallenge(method, challenge string) error {
	if method != "S256" || !pluginPKCEChallengePattern.MatchString(challenge) {
		return pluginError(http.StatusBadRequest, "INVALID_PKCE_CHALLENGE", "PKCE challenge 无效")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(challenge)
	if err != nil || len(decoded) != sha256.Size {
		return pluginError(http.StatusBadRequest, "INVALID_PKCE_CHALLENGE", "PKCE challenge 无效")
	}
	return nil
}

// verifyPluginPKCE 校验 token 端 verifier：长度/字符集符合 RFC 7636，且 S256 结果等于 challenge。
func verifyPluginPKCE(verifier, expectedChallenge string) error {
	if !pluginPKCEVerifierPattern.MatchString(verifier) {
		return pluginError(http.StatusUnauthorized, "PKCE_VERIFICATION_FAILED", "PKCE 校验失败")
	}
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != expectedChallenge {
		return pluginError(http.StatusUnauthorized, "PKCE_VERIFICATION_FAILED", "PKCE 校验失败")
	}
	return nil
}

func validatePluginState(state string) error {
	if len(state) < 16 || len(state) > 256 {
		return pluginError(http.StatusBadRequest, "INVALID_STATE", "state 无效")
	}
	return nil
}

func validatePluginOjUID(platform, ojUID string) error {
	if platform == pluginPlatformQOJ {
		if !qojUsernamePattern.MatchString(ojUID) {
			return pluginError(http.StatusBadRequest, "INVALID_OJ_UID", "QOJ 用户名无效")
		}
		return nil
	}
	if !luoguUIDPattern.MatchString(ojUID) {
		return pluginError(http.StatusBadRequest, "INVALID_OJ_UID", "洛谷 UID 无效")
	}
	return nil
}

// validatePluginAuthorizeRequest 校验授权码入参（先风险确认，再平台/客户端/PKCE/state）。
func validatePluginAuthorizeRequest(req *AuthorizeCodeRequest) error {
	if req == nil {
		return pluginError(http.StatusBadRequest, "INVALID_REQUEST", "授权参数不完整")
	}
	if !req.RiskAccepted {
		return pluginError(http.StatusBadRequest, "RISK_ACCEPTANCE_REQUIRED", "请先阅读并确认风险协议")
	}
	if req.RiskVersion != PluginRiskVersion {
		return pluginError(http.StatusBadRequest, "RISK_VERSION_MISMATCH", "风险协议版本已更新，请重新确认")
	}
	if req.Scope != PluginScope {
		return pluginError(http.StatusBadRequest, "INVALID_SCOPE", "授权范围无效")
	}
	platform, err := normalizePluginPlatform(req.Platform)
	if err != nil {
		return err
	}
	if err := validatePluginOjUID(platform, req.OjUID); err != nil {
		return err
	}
	if strings.TrimSpace(req.ClientKind) != PluginClientKind {
		return pluginError(http.StatusBadRequest, "INVALID_CLIENT_KIND", "客户端类型无效")
	}
	if n := len(strings.TrimSpace(req.ClientVersion)); n == 0 || n > 32 {
		return pluginError(http.StatusBadRequest, "INVALID_CLIENT_VERSION", "客户端版本无效")
	}
	if err := validatePluginPKCEChallenge(req.CodeChallengeMethod, req.CodeChallenge); err != nil {
		return err
	}
	return validatePluginState(req.State)
}

// pluginAuthorizationGrant 是授权码在 Redis 里的载荷。
type pluginAuthorizationGrant struct {
	UserID        int64     `json:"userId"`
	OjUID         string    `json:"ojUid"`
	Platform      string    `json:"platform"`
	ClientKind    string    `json:"clientKind"`
	ClientVersion string    `json:"clientVersion"`
	CodeChallenge string    `json:"codeChallenge"`
	State         string    `json:"state"`
	RiskVersion   string    `json:"riskVersion"`
	Scope         string    `json:"scope"`
	AcceptedAt    time.Time `json:"acceptedAt"`
}

// -------------------------------------------------------------------- 接口

// AuthorizeCode 生成一次性授权码（Cookie 会话；登录由中间件保证）。
func (s *PluginAuthorizationService) AuthorizeCode(ctx context.Context, req *AuthorizeCodeRequest) (*AuthorizeCodeReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, pluginError(http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
	}
	// 教师（role3）没有 OJ：直接拒绝授权码申请（spec §3.2 绑定 OJ）。
	if !sess.CanBindOJ() {
		return nil, pluginError(http.StatusForbidden, "TEACHER_NOT_ALLOWED", "教师账号不支持绑定 OJ")
	}
	if err := validatePluginAuthorizeRequest(req); err != nil {
		return nil, err
	}
	platform, _ := normalizePluginPlatform(req.Platform)
	code, err := randomPluginSecret()
	if err != nil {
		return nil, pluginError(http.StatusInternalServerError, "AUTHORIZATION_CODE_CREATE_FAILED", "创建授权码失败")
	}
	now := s.now()
	grant := pluginAuthorizationGrant{
		UserID:        sess.UserID,
		OjUID:         req.OjUID,
		Platform:      platform,
		ClientKind:    strings.TrimSpace(req.ClientKind),
		ClientVersion: strings.TrimSpace(req.ClientVersion),
		CodeChallenge: req.CodeChallenge,
		State:         req.State,
		RiskVersion:   req.RiskVersion,
		Scope:         PluginScope,
		AcceptedAt:    now,
	}
	payload, err := json.Marshal(grant)
	if err != nil {
		return nil, pluginError(http.StatusInternalServerError, "AUTHORIZATION_CODE_CREATE_FAILED", "创建授权码失败")
	}
	if err := s.codeStore.Put(ctx, pluginAuthorizationCodeKey(code), payload, pluginAuthorizationCodeTTL); err != nil {
		log.Errorf("plugin authorize: 保存授权码失败 userID=%d err=%v", sess.UserID, err)
		return nil, pluginError(http.StatusServiceUnavailable, "AUTHORIZATION_CODE_STORE_FAILED", "授权服务暂时不可用")
	}
	// B8 兜底：额外写 state → code 映射，供脚本在 postMessage 丢失时按 state 领取（TTL 与授权码一致）。
	// 写失败只降级兜底通道（postMessage 快通道仍可用），不影响本次授权码签发。
	if err := s.codeStore.Put(ctx, pluginAuthorizationCodeByStateKey(req.State), []byte(code), pluginAuthorizationCodeTTL); err != nil {
		log.Errorf("plugin authorize: 保存 state→code 映射失败 userID=%d err=%v", sess.UserID, err)
	}
	return &AuthorizeCodeReply{
		Code:      code,
		State:     req.State,
		ExpiresAt: now.Add(pluginAuthorizationCodeTTL).Unix(),
		Scope:     PluginScope,
	}, nil
}

// ClaimAuthorizationCode 是 B8 的轮询兜底：按 state 领取 authorize-code 签发的授权码。
// 无 Cookie / 无自定义 Header（脚本 GM_xmlhttpRequest anonymous:true 调用），
// 靠登录白名单放行；一次性领取（Redis GET+DEL），领取到后仍按 2 分钟一次性规则去 /token 换 token。
func (s *PluginAuthorizationService) ClaimAuthorizationCode(ctx context.Context, state, clientIP string) (*ClaimAuthorizationCodeReply, error) {
	state = strings.TrimSpace(state)
	if !pluginClaimStatePattern.MatchString(state) {
		return nil, pluginError(http.StatusBadRequest, "INVALID_STATE", "state 非法")
	}
	if s.claimLimiter != nil && !s.claimLimiter.allowClaim(state, clientIP, s.now()) {
		return nil, pluginError(http.StatusTooManyRequests, "CLAIM_RATE_LIMITED", "请求过于频繁，请稍后再试")
	}
	raw, err := s.codeStore.ClaimByState(ctx, pluginAuthorizationCodeByStateKey(state))
	if err != nil {
		if errors.Is(err, errPluginAuthorizationCodeNotFound) {
			return nil, pluginError(http.StatusNotFound, "AUTHORIZATION_CODE_NOT_READY", "尚未生成授权码")
		}
		log.Errorf("plugin claim-code: 读取 state 映射失败 err=%v", err)
		return nil, pluginError(http.StatusServiceUnavailable, "AUTHORIZATION_CODE_STORE_FAILED", "授权服务暂时不可用")
	}
	code := strings.TrimSpace(string(raw))
	if code == "" {
		return nil, pluginError(http.StatusNotFound, "AUTHORIZATION_CODE_NOT_READY", "尚未生成授权码")
	}
	return &ClaimAuthorizationCodeReply{Code: code}, nil
}

// consumeAuthorizationCode 原子消费授权码（GET+DEL），供 Token 与单测使用。
func (s *PluginAuthorizationService) consumeAuthorizationCode(ctx context.Context, code string) (*pluginAuthorizationGrant, error) {
	raw, err := s.codeStore.Consume(ctx, pluginAuthorizationCodeKey(code))
	if err != nil {
		return nil, err
	}
	var grant pluginAuthorizationGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return nil, errPluginAuthorizationCodeNotFound
	}
	return &grant, nil
}

// Token 用授权码 + PKCE verifier 换取 90 天 device_token（无 Cookie；登录白名单 + CSRF 精确豁免）。
func (s *PluginAuthorizationService) Token(ctx context.Context, req *TokenRequest) (*TokenReply, error) {
	if s.tokenLimiter != nil && !s.tokenLimiter.Allow() {
		return nil, pluginError(http.StatusTooManyRequests, "TOKEN_RATE_LIMITED", "请求过于频繁，请稍后再试")
	}
	if req == nil || strings.TrimSpace(req.Code) == "" {
		return nil, pluginError(http.StatusUnauthorized, "AUTHORIZATION_CODE_INVALID", "授权码无效或已过期")
	}
	if req.Scope != PluginScope {
		return nil, pluginError(http.StatusBadRequest, "INVALID_SCOPE", "授权范围无效")
	}
	grant, err := s.consumeAuthorizationCode(ctx, req.Code)
	if err != nil {
		if errors.Is(err, errPluginAuthorizationCodeNotFound) {
			return nil, pluginError(http.StatusUnauthorized, "AUTHORIZATION_CODE_INVALID", "授权码无效或已过期")
		}
		log.Errorf("plugin token: 消费授权码失败 err=%v", err)
		return nil, pluginError(http.StatusServiceUnavailable, "AUTHORIZATION_CODE_STORE_FAILED", "授权服务暂时不可用")
	}
	if req.State != grant.State {
		return nil, pluginError(http.StatusUnauthorized, "AUTHORIZATION_STATE_MISMATCH", "授权状态校验失败")
	}
	// 授权码已被 /token 消费：顺手清掉 state 映射，避免 claim 兜底再返回一个已消费的码。
	if s.rdb != nil {
		_ = s.rdb.Del(ctx, pluginAuthorizationCodeByStateKey(req.State)).Err()
	}
	if grant.RiskVersion != PluginRiskVersion {
		return nil, pluginError(http.StatusForbidden, "RISK_VERSION_MISMATCH", "风险协议已更新，请重新授权")
	}
	if err := verifyPluginPKCE(req.Verifier, grant.CodeChallenge); err != nil {
		return nil, err
	}
	exists, err := s.dal.UserExists(ctx, grant.UserID)
	if err != nil {
		log.Errorf("plugin token: 校验用户失败 userID=%d err=%v", grant.UserID, err)
		return nil, pluginError(http.StatusInternalServerError, "USER_LOOKUP_FAILED", "用户状态校验失败")
	}
	if !exists {
		return nil, pluginError(http.StatusUnauthorized, "UNAUTHENTICATED", "用户不存在或已删除")
	}
	deviceToken, err := randomPluginSecret()
	if err != nil {
		return nil, pluginError(http.StatusInternalServerError, "DEVICE_TOKEN_CREATE_FAILED", "创建设备授权失败")
	}
	now := s.now()
	row := &model.PluginAuthorization{
		UserID:        grant.UserID,
		Provider:      pluginProvider(grant.Platform),
		Platform:      grant.Platform,
		OjUID:         grant.OjUID,
		ClientKind:    grant.ClientKind,
		ClientVersion: grant.ClientVersion,
		TokenHash:     HashPluginToken(deviceToken),
		RiskVersion:   grant.RiskVersion,
		Scope:         PluginScope,
		AcceptedAt:    grant.AcceptedAt,
		ExpiresAt:     now.Add(pluginDeviceTokenTTL),
	}
	if err := s.dal.Create(ctx, row); err != nil {
		log.Errorf("plugin token: 创建授权失败 userID=%d err=%v", grant.UserID, err)
		return nil, pluginError(http.StatusInternalServerError, "DEVICE_TOKEN_CREATE_FAILED", "创建设备授权失败")
	}
	return &TokenReply{
		DeviceToken:     deviceToken,
		AuthorizationID: uint64(row.ID),
		ExpiresAt:       row.ExpiresAt.Unix(),
		Scope:           PluginScope,
	}, nil
}

// ListAuthorizations 返回本人设备列表（Cookie 会话）。
func (s *PluginAuthorizationService) ListAuthorizations(ctx context.Context) (*ListAuthorizationsReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, pluginError(http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
	}
	rows, err := s.dal.ListByUser(ctx, sess.UserID)
	if err != nil {
		log.Errorf("plugin list: 查询授权失败 userID=%d err=%v", sess.UserID, err)
		return nil, pluginError(http.StatusInternalServerError, "AUTHORIZATION_LIST_FAILED", "加载授权失败")
	}
	items := make([]PluginAuthorizationItem, 0, len(rows))
	for i := range rows {
		items = append(items, pluginAuthorizationItem(rows[i]))
	}
	return &ListAuthorizationsReply{Authorizations: items}, nil
}

// AdminListAuthorizations 是管理员/教练的授权列表（分页 + keyword + status + platform）。
func (s *PluginAuthorizationService) AdminListAuthorizations(ctx context.Context, req *AdminListAuthorizationsRequest) (*AdminListAuthorizationsReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, pluginError(http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
	}
	if !sess.IsCoachOrAdmin() {
		return nil, pluginError(http.StatusForbidden, "PLUGIN_AUTHORIZATION_PERMISSION_DENIED", "需要教练或管理员权限")
	}
	pageNum, pageSize := int64(1), int64(pluginAdminDefaultPageSize)
	if req != nil {
		if req.PageNum > 0 {
			pageNum = req.PageNum
		}
		if req.PageSize > 0 {
			pageSize = req.PageSize
		}
		if pageSize > pluginAdminMaxPageSize {
			pageSize = pluginAdminMaxPageSize
		}
	}
	status := ""
	if req != nil {
		status = strings.TrimSpace(req.Status)
	}
	switch status {
	case "", "all", "active", "expired", "revoked":
	default:
		return nil, pluginError(http.StatusBadRequest, "INVALID_STATUS", "授权状态无效")
	}
	provider := ""
	if req != nil && strings.TrimSpace(req.Platform) != "" {
		platform, err := normalizePluginPlatform(req.Platform)
		if err != nil {
			return nil, err
		}
		provider = pluginProvider(platform)
	}
	filter := dal.PluginAuthorizationAdminFilter{
		PageNum: int(pageNum), PageSize: int(pageSize),
		Status: status, Provider: provider,
	}
	if req != nil {
		filter.Keyword = strings.TrimSpace(req.Keyword)
	}
	rows, total, err := s.dal.AdminList(ctx, filter)
	if err != nil {
		log.Errorf("plugin admin list: 查询失败 err=%v", err)
		return nil, pluginError(http.StatusInternalServerError, "AUTHORIZATION_LIST_FAILED", "加载授权失败")
	}
	now := s.now()
	items := make([]AdminPluginAuthorizationItem, 0, len(rows))
	for i := range rows {
		row := rows[i]
		item := AdminPluginAuthorizationItem{
			PluginAuthorizationItem: pluginAuthorizationItem(row.PluginAuthorization),
			UserID:                  row.UserID,
			Username:                row.Username,
			Name:                    row.Name,
		}
		switch {
		case row.RevokedAt != nil:
			item.Status = "revoked"
		case !now.Before(row.ExpiresAt):
			item.Status = "expired"
		default:
			item.Status = "active"
		}
		items = append(items, item)
	}
	return &AdminListAuthorizationsReply{List: items, Total: total, PageNum: pageNum, PageSize: pageSize}, nil
}

// Revoke 撤销本人授权：authorizationId 或 all=true 二选一。
func (s *PluginAuthorizationService) Revoke(ctx context.Context, req *RevokeRequest) (*RevokeReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, pluginError(http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
	}
	if req == nil || (req.All && req.AuthorizationID != 0) || (!req.All && req.AuthorizationID == 0) {
		return nil, pluginError(http.StatusBadRequest, "INVALID_REQUEST", "撤销参数无效")
	}
	now := s.now()
	rows, err := s.dal.RevokeOwn(ctx, sess.UserID, req.AuthorizationID, req.All, now)
	if err != nil {
		log.Errorf("plugin revoke: 撤销失败 userID=%d err=%v", sess.UserID, err)
		return nil, pluginError(http.StatusInternalServerError, "AUTHORIZATION_REVOKE_FAILED", "撤销授权失败")
	}
	if err := s.dal.MarkRevoked(ctx, rows, now, pluginRevokedMinTTL); err != nil {
		// DB 已提交且 Validate 会先查 revoked_at，Redis 标记失败只降级为少一层快速短路。
		log.Errorf("plugin revoke: 写 Redis 撤销标记失败 userID=%d count=%d err=%v", sess.UserID, len(rows), err)
	}
	// P1-1：撤销后终止该用户该平台在途同步会话（Redis terminated + 清 active/cooldown）。
	revokeClientSyncSessionsBestEffort(ctx, s.sessionRevoker, rows)
	return &RevokeReply{RevokedCount: len(rows)}, nil
}

// revokeClientSyncSessionsBestEffort 终止在途同步会话；失败只记日志，不回滚已提交的 DB 撤销。
// 即使这里失败，Page/Status 也会因 Redis 撤销标记被 fail-closed 拒绝（同步侧双保险）。
func revokeClientSyncSessionsBestEffort(ctx context.Context, revoker ClientSyncSessionRevoker, rows []model.PluginAuthorization) {
	if revoker == nil {
		return
	}
	seen := make(map[string]struct{}, len(rows))
	for i := range rows {
		key := fmt.Sprintf("%d:%s", rows[i].UserID, rows[i].Platform)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if err := revoker.RevokeClientSyncSessions(ctx, rows[i].UserID, rows[i].Platform); err != nil {
			log.Warnf("plugin revoke: 终止在途同步会话失败 userID=%d platform=%s err=%v", rows[i].UserID, rows[i].Platform, err)
		}
	}
}

func pluginAuthorizationItem(row model.PluginAuthorization) PluginAuthorizationItem {
	item := PluginAuthorizationItem{
		ID:            uint64(row.ID),
		Provider:      row.Provider,
		Platform:      row.Platform,
		OjUID:         row.OjUID,
		ClientKind:    row.ClientKind,
		ClientVersion: row.ClientVersion,
		RiskVersion:   row.RiskVersion,
		Scope:         row.Scope,
		AcceptedAt:    row.AcceptedAt.Unix(),
		ExpiresAt:     row.ExpiresAt.Unix(),
		CreatedAt:     row.CreatedAt.Unix(),
	}
	if row.LastUsedAt != nil {
		unix := row.LastUsedAt.Unix()
		item.LastUsedAt = &unix
	}
	if row.RevokedAt != nil {
		unix := row.RevokedAt.Unix()
		item.RevokedAt = &unix
	}
	return item
}
