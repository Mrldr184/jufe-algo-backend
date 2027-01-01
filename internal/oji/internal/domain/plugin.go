package domain

// 插件授权与同步会话的纯规则（《数据从哪里来》）。
//
// 不 import pgx/river/http：只做哈希、PKCE、限额、版本判定等可单测的纯函数。

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/platform/problem"
)

const (
	// PluginScope is the only allowed scope (《数据从哪里来》).
	PluginScope = "oj.sync"
	// PluginRiskVersion must match the frontend authorization page and the userscript.
	PluginRiskVersion = "2026-12-04-v1"
	// PluginMinProtocol is the lowest accepted X-Plugin-Protocol-Version.
	PluginMinProtocol = 1
	// PluginCodeTTL is how long a one-time code lives after being claimed.
	PluginCodeTTL = 2 * time.Minute
	// PluginTokenTTL is the device-token lifetime (90 days).
	PluginTokenTTL = 90 * 24 * time.Hour
	// PluginSessionTTL is the sync-session TTL (30 minutes).
	PluginSessionTTL = 30 * time.Minute
	// PluginPageDelaySeconds is the recommended inter-page delay returned by start.
	// The contract field is whole seconds; existing plugin scripts throttle on it, so
	// round up to 1 rather than dropping the delay to 0.
	PluginPageDelaySeconds = 1
)

// 授权派生状态（《接口怎么走》：effective_status 由服务端时钟计算，不是库内原值）。
const (
	AuthStatusPending = "PENDING"
	AuthStatusActive  = "ACTIVE"
	AuthStatusExpired = "EXPIRED"
	AuthStatusRevoked = "REVOKED"
)

// PluginAuthorization is one oj.plugin_authorizations row (no plaintext fields).
//
// It lives in the pure domain package so the effective-status rule and the overview
// projection can share one representation with the use cases (app aliases this type).
type PluginAuthorization struct {
	ID            string
	UserID        string
	Platform      string
	Status        string
	Scope         string
	ClientKind    *string
	ClientVersion *string
	RiskVersion   *string
	CodeHash      string
	ClaimCodeHash string
	Challenge     string
	CodeExpiresAt *time.Time
	ClaimedAt     *time.Time
	ConsumedAt    *time.Time
	ExpiresAt     *time.Time
	RevokedAt     *time.Time
	LastUsedAt    *time.Time
	CreatedAt     time.Time
	// Account is the public OJ handle recorded from the plugin's sync start
	// (empty until a plugin reports it; legacy rows never have one).
	Account string
}

// EffectiveAuthorizationStatus derives the only usable authorization status at now.
//
// Priority: a revocation timestamp wins over the stored status; a PENDING grant is not
// usable even after its claim code expires (it is only displayable/revocable); ACTIVE
// requires an expiry strictly after now; everything else fails closed to EXPIRED.
func EffectiveAuthorizationStatus(a PluginAuthorization, now time.Time) string {
	if a.RevokedAt != nil || a.Status == AuthStatusRevoked {
		return AuthStatusRevoked
	}
	if a.Status == AuthStatusPending {
		return AuthStatusPending
	}
	if a.Status == AuthStatusActive && a.ExpiresAt != nil && a.ExpiresAt.After(now) {
		return AuthStatusActive
	}
	return AuthStatusExpired
}

// Syncable reports whether the authorization currently grants a usable device
// token (ACTIVE, not revoked, and not expired). It is the single rule behind the
// plugin sync start, session authorization and the effective bound relation.
func (a PluginAuthorization) Syncable(now time.Time) bool {
	return EffectiveAuthorizationStatus(a, now) == AuthStatusActive
}

// PublicAccount returns the OJ handle an authorization may expose on the public
// user profile: only an effective ACTIVE grant with a recorded account that passes
// the shared public handle rule qualifies. Revoked, expired, pending, blank or
// malformed grants expose nothing so API output matches what the page can link.
func (a PluginAuthorization) PublicAccount(now time.Time) (string, bool) {
	if !a.Syncable(now) {
		return "", false
	}
	return ojcatalog.PublicHandle(a.Platform, a.Account)
}

// PluginAccountMaxLength bounds a plugin-reported OJ handle (same limit as the
// public UserOJAccount.username field).
const PluginAccountMaxLength = 64

// NormalizePluginAccount trims and validates the OJ account reported with a sync
// session start. Empty input means "not provided" (old plugins omit the field) and
// returns "" without error. Non-empty input must pass the same public handle rule
// (ojcatalog.PublicHandle) used by the read projections and the profile links.
func NormalizePluginAccount(platform, raw string) (string, error) {
	account := strings.TrimSpace(raw)
	if account == "" {
		return "", nil
	}
	if normalized, ok := ojcatalog.PublicHandle(platform, raw); ok {
		return normalized, nil
	}
	if len(utf16.Encode([]rune(account))) > PluginAccountMaxLength {
		return "", problem.ErrInvalid("account 长度不能超过 64。")
	}
	for _, r := range account {
		if r == '\uFEFF' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", problem.ErrInvalid("account 不能包含空白或控制字符。")
		}
	}
	if strings.ToUpper(strings.TrimSpace(platform)) == ojcatalog.LuoGu {
		return "", problem.ErrInvalid("洛谷 account 必须是 1..20 位数字 UID。")
	}
	return "", problem.ErrInvalid("account 格式不合法。")
}

// ValidatePluginPlatform rejects platforms the plugin cannot sync.
func ValidatePluginPlatform(platform string) error {
	code := strings.ToUpper(strings.TrimSpace(platform))
	if spec, ok := ojcatalog.ByCode(code); ok && spec.Channel == ojcatalog.ChannelPlugin {
		return nil
	}
	return problem.ErrInvalid("插件同步仅支持 LUOGU / QOJ / ATCODER。")
}

// HashSecret returns the stored, non-reversible form of a credential (sha256 hex).
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// RandomSecret mints a URL-safe random credential (32 bytes = 43 chars).
func RandomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// NewClaimCode mints the one-time claim code shown on the authorization page.
func NewClaimCode() (string, error) { return RandomSecret() }

// PKCEChallenge derives the S256 challenge from a verifier (RFC 7636 §4.2).
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ValidateCodeVerifier enforces the RFC 7636 length/charset (43..128 base64url).
func ValidateCodeVerifier(verifier string) error {
	if len(verifier) < 43 || len(verifier) > 128 {
		return problem.ErrInvalid("code_verifier 长度必须是 43..128。")
	}
	for _, r := range verifier {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return problem.ErrInvalid("code_verifier 含非法字符。")
		}
	}
	return nil
}

// VerifyPKCE reports whether challenge equals S256(verifier).
func VerifyPKCE(verifier, challenge string) bool {
	return subtle.ConstantTimeCompare([]byte(PKCEChallenge(verifier)), []byte(challenge)) == 1
}

// ValidateChallenge enforces the S256 challenge shape (43 base64url chars).
func ValidateChallenge(challenge string) error {
	if len(challenge) != 43 {
		return problem.ErrInvalid("code_challenge 必须是 43 字符的 base64url。")
	}
	return nil
}

// ProtocolOK reports whether a client protocol version is acceptable.
func ProtocolOK(version int) bool { return version >= PluginMinProtocol }

// SyncLimits are the per-platform hard caps (《数据从哪里来》).
type SyncLimits struct {
	PerPage    int
	MaxPages   int
	MaxRecords int
}

// LimitsFor returns the caps for one plugin platform (the catalogue is the only source).
func LimitsFor(platform string) SyncLimits {
	code := strings.ToUpper(strings.TrimSpace(platform))
	if spec, ok := ojcatalog.ByCode(code); ok && spec.Channel == ojcatalog.ChannelPlugin {
		return SyncLimits{PerPage: spec.Limits.PerPage, MaxPages: spec.Limits.MaxPages, MaxRecords: spec.Limits.MaxRecords}
	}
	fallback, _ := ojcatalog.ByCode(ojcatalog.LuoGu)
	return SyncLimits{PerPage: fallback.Limits.PerPage, MaxPages: fallback.Limits.MaxPages, MaxRecords: fallback.Limits.MaxRecords}
}

// ValidatePerPage rejects a page size above the platform cap.
func ValidatePerPage(platform string, perPage int) error {
	if perPage < 1 || perPage > LimitsFor(platform).PerPage {
		return problem.ErrInvalid("per_page 超出该平台上限。")
	}
	return nil
}
