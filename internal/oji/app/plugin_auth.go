package app

// 插件授权用例（W3d 切片 A；《数据从哪里来》）。
//
// 凭据纪律：code / claim_code / token 的**明文只出现在各自响应里一次**，服务端只存 sha256 hex；
// 本文件不记录日志、不把明文放进任何返回结构（除 Create/Claim/Exchange 的三个明文出口）。
// 审计摘要走 operation_logs（07 无 client_sync_audits 表），只写 id/status/counts，绝不含凭据。

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// PluginAuthorization is the domain row type; the app layer aliases it so existing
// call sites keep working while the pure effective-status rule lives in one place.
type PluginAuthorization = domain.PluginAuthorization

// PluginStore is the persistence port for plugin authorizations (tx-aware via ctx).
type PluginStore interface {
	// LockSlot takes the transaction-scoped advisory lock of one (user, platform)
	// slot. It MUST be called inside the caller's transaction and BEFORE any read
	// or write of the authorization rows of that pair: the single-ACTIVE invariant
	// is enforced by a guarded UPDATE, and without the lock two concurrent
	// exchanges of two different PENDING rows each pass their own NOT EXISTS.
	LockSlot(ctx context.Context, userID, platform string) error
	Insert(ctx context.Context, in PluginAuthorization) (PluginAuthorization, error)
	ListByUser(ctx context.Context, userID string) ([]PluginAuthorization, error)
	GetByID(ctx context.Context, id string) (PluginAuthorization, error)
	// ActiveExists reports whether the user already holds a live device token
	// for the platform (contract 409 on a second grant until revoked).
	ActiveExists(ctx context.Context, userID, platform string) (bool, error)
	// ActiveExistsExcept is ActiveExists excluding one row id (the exchange target).
	ActiveExistsExcept(ctx context.Context, userID, platform, exceptID string) (bool, error)
	Revoke(ctx context.Context, id, userID string) (PluginAuthorization, error)
	Claim(ctx context.Context, claimCodeHash string) (PluginAuthorization, error)
	ByCodeHash(ctx context.Context, codeHash string) (PluginAuthorization, error)
	SetCode(ctx context.Context, id, codeHash string, expiresAt time.Time) error
	// Activate performs the PENDING→ACTIVE exchange with the single-ACTIVE guard in
	// the same SQL statement; 0 rows is classified by Exchange (409 vs 422).
	Activate(ctx context.Context, codeHash, userID, platform, tokenHash, clientKind, clientVersion string,
		expiresAt time.Time) (PluginAuthorization, error)
	ByTokenHash(ctx context.Context, tokenHash string) (PluginAuthorization, error)
	// TerminateSyncByAuthorization closes the authorization's in-flight sync work in
	// the caller's transaction: ACTIVE sessions become TERMINATED and their RUNNING runs
	// become TERMINATED with completion_reason=revoked, finished_at=at.
	TerminateSyncByAuthorization(ctx context.Context, authorizationID string, at time.Time) error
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
	// ErrPluginAuthorizationActive: the platform already has a live device token;
	// revoke it first (409 ALREADY_EXISTS, private.yaml#postPluginAuthorization).
	ErrPluginAuthorizationActive = problem.ErrConflict(problem.AlreadyExists,
		"该平台已有生效中的插件授权，请先撤销后再重新授权。")
	// ErrPluginProtocolTooOld: X-Plugin-Protocol-Version below the minimum (426).
	ErrPluginProtocolTooOld = problem.New(problem.UpgradeRequired,
		"插件协议版本过旧，请升级到最新版本后重试。")
)

// PluginAuthService owns the authorization state machine.
//
// CreateGrant and Exchange both serialize on the (user, platform) advisory lock
// inside one transaction: the single-ACTIVE invariant (《数据从哪里来》) is only
// guaranteed when the guard read/write is serialized with its competitor.
type PluginAuthService struct {
	store  PluginStore
	tx     TxRunner
	clock  Clock
	ids    IDGenerator
	audit  AuditWriter
	logger *slog.Logger
}

// NewPluginAuthService builds the service. tx must be the composition root's
// transaction runner (platform/db); the grant/exchange paths run in it.
// auditWriter may be nil: audit is observability, never correctness (ADR-009).
func NewPluginAuthService(store PluginStore, tx TxRunner, clk Clock, ids IDGenerator,
	auditWriter AuditWriter, logger *slog.Logger) *PluginAuthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &PluginAuthService{store: store, tx: tx, clock: clk, ids: ids,
		audit: auditWriter, logger: logger}
}

// PluginGrant is the authorization response; ClaimCode is the only plaintext exit.
type PluginGrant struct {
	Authorization    PluginAuthorization
	ClaimCode        string
	AuthorizationURL string
}

// CreateGrant issues a PENDING authorization (code + claim code + PKCE challenge).
//
// Authorization is the first step (《权限与可见性》): the matrix row oj_account.bind/sync
// is self-only and TEACHER is denied (《权限与可见性》), so a teacher gets 403
// before any row is written. A platform may hold at most one live device token:
// while an ACTIVE authorization exists a new grant answers 409 ALREADY_EXISTS
// and the caller must revoke first (private.yaml#postPluginAuthorization).
//
// The pre-check and the INSERT are one transaction behind the (user, platform)
// advisory lock (PluginStore.LockSlot), so a concurrent exchange of a sibling
// PENDING row cannot become ACTIVE between this check and this INSERT.
func (s *PluginAuthService) CreateGrant(ctx context.Context, actor authz.Principal,
	platform, challenge, clientKind, clientVersion, riskVersion string) (PluginGrant, error) {
	if err := authz.Authorize(actor, authz.OJAccountBindSync,
		authz.Attrs{OwnerID: actor.UserID}); err != nil {
		return PluginGrant{}, err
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
	var grant PluginGrant
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		var inner error
		grant, inner = s.insertGrant(txCtx, actor.UserID, platform, grantInput{
			Challenge: challenge, ClientKind: clientKind,
			ClientVersion: clientVersion, RiskVersion: riskVersion,
		})
		return inner
	})
	if err != nil {
		return PluginGrant{}, err
	}
	s.auditGrant(ctx, actor, grant)
	return grant, nil
}

// grantInput carries the optional fields of one authorization request.
type grantInput struct {
	Challenge     string
	ClientKind    string
	ClientVersion string
	RiskVersion   string
}

// insertGrant is CreateGrant's locked critical section: take the (user, platform)
// slot lock, re-check the single-ACTIVE rule, insert the PENDING row.
//
// Lock first, read second: the ActiveExists pre-check is only a sound guard when no
// concurrent grant/exchange of the same pair can slip in between check and INSERT.
// It MUST run inside the caller's transaction (advisory xact lock semantics).
func (s *PluginAuthService) insertGrant(ctx context.Context, userID, platform string,
	in grantInput) (PluginGrant, error) {
	if err := s.store.LockSlot(ctx, userID, platform); err != nil {
		return PluginGrant{}, err
	}
	active, err := s.store.ActiveExists(ctx, userID, platform)
	if err != nil {
		return PluginGrant{}, err
	}
	if active {
		return PluginGrant{}, ErrPluginAuthorizationActive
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
	expires := s.clock.Now().Add(domain.PluginCodeTTL)
	created, err := s.store.Insert(ctx, PluginAuthorization{
		ID: id.String(), UserID: userID, Platform: platform, Status: "PENDING",
		Scope: domain.PluginScope, ClientKind: optionalString(in.ClientKind),
		ClientVersion: optionalString(in.ClientVersion), RiskVersion: optionalString(in.RiskVersion),
		CodeHash: domain.HashSecret(code), ClaimCodeHash: domain.HashSecret(claimCode),
		Challenge: in.Challenge, CodeExpiresAt: &expires,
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

// Revoke flips the authorization to REVOKED (fail-closed) in ONE transaction with
// closing its in-flight sync work: ACTIVE sessions are terminated and their RUNNING runs
// finish as TERMINATED/revoked so the overview never shows a revoked authorization as
// still syncing.
//
// Idempotent: revoking an already-revoked authorization of the caller still
// answers 204 and leaves the first revoked_at untouched
// (private.yaml#deletePluginAuthorization). Missing/foreign ids stay 404.
func (s *PluginAuthService) Revoke(ctx context.Context, actor authz.Principal, id string) error {
	if actor.UserID == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	now := s.clock.Now()
	var row PluginAuthorization
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		existing, err := s.store.GetByID(txCtx, id)
		if err != nil {
			return err
		}
		if existing.UserID != actor.UserID {
			return ErrPluginAuthorizationNotFound
		}
		if err := s.store.LockSlot(txCtx, existing.UserID, existing.Platform); err != nil {
			return err
		}
		revoked, err := s.store.Revoke(txCtx, id, actor.UserID)
		if err != nil {
			return err
		}
		if err := s.store.TerminateSyncByAuthorization(txCtx, revoked.ID, now); err != nil {
			return err
		}
		row = revoked
		return nil
	})
	if err != nil {
		return err
	}
	s.auditRevoke(ctx, actor, row)
	return nil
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
//
// The PENDING→ACTIVE transition is guarded inside the UPDATE itself (《数据从哪里来》):
// if another ACTIVE authorization already exists for the same (user, platform),
// the statement updates 0 rows and this method answers 409 ALREADY_EXISTS. The
// rejected row stays PENDING (not consumed), so revoking the old token and
// retrying the same code works inside its 2-minute window. A consumed code or
// an expired one still answers 422 (the row itself is excluded from the guard),
// preserving the one-shot semantics.
//
// The guarded UPDATE runs in one transaction behind the same (user, platform)
// advisory lock CreateGrant takes. That serialization is what makes the guard
// sound: without it two concurrent exchanges of two *different* PENDING rows of
// the same pair both read a snapshot without the other and both commit ACTIVE.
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
	var activated PluginAuthorization
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		// The lock key is the PENDING row's (user, platform): the pair CreateGrant
		// locks and the pair the guarded UPDATE inspects. It only locates the lock;
		// authentication stays with the code + PKCE check above.
		if err := s.store.LockSlot(txCtx, pending.UserID, pending.Platform); err != nil {
			return err
		}
		row, err := s.store.Activate(txCtx, codeHash, pending.UserID, pending.Platform,
			domain.HashSecret(token), derefString(in.ClientKind), derefString(in.ClientVersion), expires)
		if err != nil {
			if errors.Is(err, ErrPluginCodeInvalid) {
				// 0 rows is ambiguous at the SQL layer: invalid/consumed/expired code, or
				// another live token. Only the latter is a 409; the row being exchanged is
				// excluded so replaying an already-activated code still answers 422.
				blocked, checkErr := s.store.ActiveExistsExcept(txCtx, pending.UserID, pending.Platform, pending.ID)
				if checkErr != nil {
					return checkErr
				}
				if blocked {
					return ErrPluginAuthorizationActive
				}
			}
			return err
		}
		activated = row
		return nil
	})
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
	if domain.EffectiveAuthorizationStatus(row, s.clock.Now()) != domain.AuthStatusActive {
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
