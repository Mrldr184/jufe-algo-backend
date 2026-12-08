package app

// 插件授权用例（W3d 切片 A；08 §2.8）。
//
// 凭据纪律：code / claim_code / token 的**明文只出现在各自响应里一次**，服务端只存 sha256 hex；
// 本文件不记录日志、不把明文放进任何返回结构（除 Create/Claim/Exchange 的三个明文出口）。
// 审计摘要走 operation_logs（07 无 client_sync_audits 表），只写 id/status/counts，绝不含凭据。

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// PluginAuthorization is one oj.plugin_authorizations row (no plaintext fields).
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
}

// PluginStore is the persistence port for plugin authorizations (tx-aware via ctx).
type PluginStore interface {
	Insert(ctx context.Context, in PluginAuthorization) (PluginAuthorization, error)
	ListByUser(ctx context.Context, userID string) ([]PluginAuthorization, error)
	GetByID(ctx context.Context, id string) (PluginAuthorization, error)
	Revoke(ctx context.Context, id, userID string) (PluginAuthorization, error)
	Claim(ctx context.Context, claimCodeHash string) (PluginAuthorization, error)
	ByCodeHash(ctx context.Context, codeHash string) (PluginAuthorization, error)
	SetCode(ctx context.Context, id, codeHash string, expiresAt time.Time) error
	Activate(ctx context.Context, codeHash, tokenHash, clientKind, clientVersion string,
		expiresAt time.Time) (PluginAuthorization, error)
	ByTokenHash(ctx context.Context, tokenHash string) (PluginAuthorization, error)
}

// Plugin errors (problem+json; handler层直接交错误编码器).
var (
	// ErrPluginAuthorizationNotFound hides "missing" and "not yours".
	ErrPluginAuthorizationNotFound = problem.ErrNotFound("插件授权不存在。")
	// ErrPluginClaimConflict: the claim code was already used (409, one-shot).
	ErrPluginClaimConflict = problem.ErrConflict(problem.AlreadyExists, "领取码已被使用，请重新发起授权。")
	// ErrPluginCodeInvalid: the one-time code is expired/consumed/PKCE-mismatched.
	ErrPluginCodeInvalid = problem.ErrUnprocessable("授权码无效或已使用，请重新授权。")
	// ErrPluginTokenInvalid: revoked/unknown token (401 fail-closed).
	ErrPluginTokenInvalid = problem.ErrUnauthenticated("插件凭据无效或已撤销。")
	// ErrPluginProtocolTooOld: X-Plugin-Protocol-Version below the minimum (426).
	ErrPluginProtocolTooOld = problem.New(problem.UpgradeRequired,
		"插件协议版本过旧，请升级到最新版本后重试。")
)

// PluginAuthService owns the authorization state machine.
type PluginAuthService struct {
	store  PluginStore
	clock  Clock
	ids    IDGenerator
	logger *slog.Logger
}

// NewPluginAuthService builds the service.
func NewPluginAuthService(store PluginStore, clk Clock, ids IDGenerator, logger *slog.Logger) *PluginAuthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &PluginAuthService{store: store, clock: clk, ids: ids, logger: logger}
}

// PluginGrant is the authorization response; ClaimCode is the only plaintext exit.
type PluginGrant struct {
	Authorization    PluginAuthorization
	ClaimCode        string
	AuthorizationURL string
}

// CreateGrant issues a PENDING authorization (code + claim code + PKCE challenge).
func (s *PluginAuthService) CreateGrant(ctx context.Context, actor authz.Principal,
	platform, challenge, clientKind, clientVersion, riskVersion string) (PluginGrant, error) {
	if actor.UserID == "" {
		return PluginGrant{}, problem.ErrUnauthenticated("请先登录。")
	}
	platform = strings.ToUpper(strings.TrimSpace(platform))
	if err := domain.ValidatePluginPlatform(platform); err != nil {
		return PluginGrant{}, err
	}
	if err := domain.ValidateChallenge(challenge); err != nil {
		return PluginGrant{}, err
	}
	if riskVersion != "" && riskVersion != domain.PluginRiskVersion {
		return PluginGrant{}, problem.ErrUnprocessable("风险协议版本已更新，请重新阅读并确认。")
	}
	id, err := s.ids.New()
	if err != nil {
		return PluginGrant{}, err
	}
	code, err := domain.RandomSecret()
	if err != nil {
		return PluginGrant{}, err
	}
	claimCode, err := domain.NewClaimCode()
	if err != nil {
		return PluginGrant{}, err
	}
	now := s.clock.Now()
	expires := now.Add(domain.PluginCodeTTL)
	created, err := s.store.Insert(ctx, PluginAuthorization{
		ID: id.String(), UserID: actor.UserID, Platform: platform, Status: "PENDING",
		Scope: domain.PluginScope, ClientKind: optionalString(clientKind),
		ClientVersion: optionalString(clientVersion), RiskVersion: optionalString(riskVersion),
		CodeHash: domain.HashSecret(code), ClaimCodeHash: domain.HashSecret(claimCode),
		Challenge: challenge, CodeExpiresAt: &expires,
	})
	if err != nil {
		return PluginGrant{}, err
	}
	return PluginGrant{Authorization: created, ClaimCode: claimCode,
		AuthorizationURL: "/plugin/authorize?id=" + created.ID}, nil
}

// List returns the caller's authorizations (no plaintext, ever).
func (s *PluginAuthService) List(ctx context.Context, actor authz.Principal) ([]PluginAuthorization, error) {
	if actor.UserID == "" {
		return nil, problem.ErrUnauthenticated("请先登录。")
	}
	return s.store.ListByUser(ctx, actor.UserID)
}

// Revoke flips the authorization to REVOKED (fail-closed; idempotent 404 on replay).
func (s *PluginAuthService) Revoke(ctx context.Context, actor authz.Principal, id string) error {
	if actor.UserID == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	_, err := s.store.Revoke(ctx, id, actor.UserID)
	return err
}

// ClaimRequest is the public claim_code exchange input.
type ClaimRequest struct{ ClaimCode string }

// ClaimResult carries the one-shot plugin code (only plaintext exit for it).
type ClaimResult struct {
	Code      string
	ExpiresAt time.Time
	Challenge string
}

// Claim consumes the claim code exactly once and mints a one-time plugin code.
func (s *PluginAuthService) Claim(ctx context.Context, claimCode string) (ClaimResult, error) {
	claimCode = strings.TrimSpace(claimCode)
	if claimCode == "" {
		return ClaimResult{}, problem.ErrInvalid("claim_code 不能为空。")
	}
	row, err := s.store.Claim(ctx, domain.HashSecret(claimCode))
	if err != nil {
		return ClaimResult{}, err
	}
	code, err := domain.RandomSecret()
	if err != nil {
		return ClaimResult{}, err
	}
	// The code must be usable by /api/plugin/tokens; rotate code_hash + expiry atomically.
	expires := s.clock.Now().Add(domain.PluginCodeTTL)
	if err := s.store.SetCode(ctx, row.ID, domain.HashSecret(code), expires); err != nil {
		return ClaimResult{}, err
	}
	return ClaimResult{Code: code, ExpiresAt: expires, Challenge: row.Challenge}, nil
}

// TokenRequest is the PKCE exchange input.
type TokenRequest struct {
	Code, CodeVerifier                     string
	ClientKind, ClientVersion, RiskVersion *string
}

// TokenResult carries the device token (only plaintext exit for it).
type TokenResult struct {
	Token     string
	ExpiresAt time.Time
	Scope     string
	// RiskVersion echoes the risk protocol version recorded on the authorization row
	// (nil when the client never sent one); the token response mirrors it.
	RiskVersion *string
}

// Exchange verifies PKCE + one-shot code and issues the 90-day device token.
func (s *PluginAuthService) Exchange(ctx context.Context, in TokenRequest) (TokenResult, error) {
	if err := domain.ValidateCodeVerifier(in.CodeVerifier); err != nil {
		return TokenResult{}, err
	}
	codeHash := domain.HashSecret(strings.TrimSpace(in.Code))
	// Load by code hash to compare the challenge before consuming the code.
	pending, err := s.store.ByCodeHash(ctx, codeHash)
	if err != nil {
		return TokenResult{}, err
	}
	if !domain.VerifyPKCE(in.CodeVerifier, pending.Challenge) {
		return TokenResult{}, ErrPluginCodeInvalid
	}
	if in.RiskVersion != nil && *in.RiskVersion != domain.PluginRiskVersion {
		return TokenResult{}, problem.ErrUnprocessable("风险协议版本已更新，请重新授权。")
	}
	token, err := domain.RandomSecret()
	if err != nil {
		return TokenResult{}, err
	}
	expires := s.clock.Now().Add(domain.PluginTokenTTL)
	activated, err := s.store.Activate(ctx, codeHash, domain.HashSecret(token),
		derefString(in.ClientKind), derefString(in.ClientVersion), expires)
	if err != nil {
		return TokenResult{}, err
	}
	return TokenResult{Token: token, ExpiresAt: expires, Scope: activated.Scope,
		RiskVersion: activated.RiskVersion}, nil
}

// Authenticate validates a device token (fail-closed: revoked/expired -> 401).
func (s *PluginAuthService) Authenticate(ctx context.Context, token string) (PluginAuthorization, error) {
	if strings.TrimSpace(token) == "" {
		return PluginAuthorization{}, ErrPluginTokenInvalid
	}
	row, err := s.store.ByTokenHash(ctx, domain.HashSecret(token))
	if err != nil {
		return PluginAuthorization{}, err
	}
	now := s.clock.Now()
	if row.Status != "ACTIVE" || row.RevokedAt != nil || (row.ExpiresAt != nil && row.ExpiresAt.Before(now)) {
		return PluginAuthorization{}, ErrPluginTokenInvalid
	}
	return row, nil
}

func optionalString(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
