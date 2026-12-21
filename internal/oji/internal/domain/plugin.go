package domain

// 插件授权与同步会话的纯规则（W3d；《数据从哪里来》）。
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
	// Legacy v1 throttled at 500ms; the contract field is whole seconds, so round up to
	// keep the throttle rather than dropping it to 0 (旧脚本据此节流).
	PluginPageDelaySeconds = 1
)

// PluginPlatforms are the browser-plugin platforms (《数据长什么样》 CHECK).
var PluginPlatforms = map[string]struct{}{"LUOGU": {}, "QOJ": {}, "ATCODER": {}}

// ValidatePluginPlatform rejects platforms the plugin cannot sync.
func ValidatePluginPlatform(platform string) error {
	if _, ok := PluginPlatforms[strings.ToUpper(strings.TrimSpace(platform))]; !ok {
		return problem.ErrInvalid("插件同步仅支持 LUOGU / QOJ / ATCODER。")
	}
	return nil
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

// LimitsFor returns the caps for one plugin platform.
func LimitsFor(platform string) SyncLimits {
	switch strings.ToUpper(strings.TrimSpace(platform)) {
	case "QOJ":
		return SyncLimits{PerPage: PluginQOJPerPage, MaxPages: PluginQOJMaxPages, MaxRecords: PluginQOJMaxRecords}
	case "ATCODER":
		return SyncLimits{PerPage: PluginAtCoderPerPage, MaxPages: PluginAtCoderMaxPages, MaxRecords: PluginAtCoderMaxRecords}
	default:
		return SyncLimits{PerPage: PluginLuoguPerPage, MaxPages: PluginLuoguMaxPages, MaxRecords: PluginLuoguMaxRecords}
	}
}

// ValidatePerPage rejects a page size above the platform cap.
func ValidatePerPage(platform string, perPage int) error {
	if perPage < 1 || perPage > LimitsFor(platform).PerPage {
		return problem.ErrInvalid("per_page 超出该平台上限。")
	}
	return nil
}
