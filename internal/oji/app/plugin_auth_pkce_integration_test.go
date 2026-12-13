//go:build integration

package app_test

// P0 端到端（app 层，真 PostgreSQL）：授权码 → claim → PKCE token 交换。
// 锁定 pluginFromRow 必须带回 Challenge/CodeHash/ClaimCodeHash；否则合法
// code + 正确 verifier 的 Exchange 会因 Challenge 为空而恒 422（08 §2.8-2）。

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/tx"
)

func TestIntegrationPluginAuthorizationPKCEExchange(t *testing.T) {
	env := w3bOpen(t)
	// The claim/activate SQL filters on DB now(); align the injected clock with real time
	// so the 2-minute code window is actually in the future.
	env.clock.now = time.Now().UTC()
	verifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	challenge := domain.PKCEChallenge(verifier)

	pluginRepo := repo.NewPluginRepo(env.pool)
	service := app.NewPluginAuthService(pluginRepo, tx.NewManager(env.pool, nil), env.clock, &w3bIDs{},
		nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	actor := authz.Principal{UserID: w3bUserA, Role: authz.RoleStudent}

	grant, err := service.CreateGrant(env.ctx, actor, "LUOGU", challenge, "userscript", "0.1.5", "")
	if err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	if grant.Authorization.Challenge != challenge {
		t.Fatalf("CreateGrant challenge = %q，want %q（插入回读必须带回 challenge）",
			grant.Authorization.Challenge, challenge)
	}
	if grant.Authorization.CodeHash == "" || grant.Authorization.ClaimCodeHash == "" {
		t.Fatalf("CreateGrant hashes = %q/%q，want non-empty",
			grant.Authorization.CodeHash, grant.Authorization.ClaimCodeHash)
	}

	claim, err := service.Claim(env.ctx, grant.ClaimCode)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if claim.Challenge != challenge {
		t.Fatalf("Claim challenge = %q，want %q（pluginFromRow 漏映射 Challenge 的 P0）",
			claim.Challenge, challenge)
	}

	codeHash := domain.HashSecret(claim.Code)
	pending, err := pluginRepo.ByCodeHash(env.ctx, codeHash)
	if err != nil {
		t.Fatalf("ByCodeHash: %v", err)
	}
	if pending.Challenge != challenge {
		t.Fatalf("ByCodeHash challenge = %q，want %q", pending.Challenge, challenge)
	}
	if pending.CodeHash != codeHash || pending.ClaimCodeHash != domain.HashSecret(grant.ClaimCode) {
		t.Fatalf("hashes = %q/%q，want %q/%q",
			pending.CodeHash, pending.ClaimCodeHash, codeHash, domain.HashSecret(grant.ClaimCode))
	}

	token, err := service.Exchange(env.ctx, app.TokenRequest{Code: claim.Code, CodeVerifier: verifier})
	if err != nil {
		t.Fatalf("Exchange with correct verifier failed（PKCE 回归）: %v", err)
	}
	if token.Token == "" || token.Scope != domain.PluginScope {
		t.Fatalf("token result = %+v，want non-empty token + scope %q", token, domain.PluginScope)
	}
	if !token.ExpiresAt.After(env.clock.Now()) {
		t.Fatalf("token expiry = %s，want after %s", token.ExpiresAt, env.clock.Now())
	}
	authenticated, err := service.Authenticate(env.ctx, token.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if authenticated.Status != "ACTIVE" || authenticated.Platform != "LUOGU" {
		t.Fatalf("authenticated row = %+v，want ACTIVE/LUOGU", authenticated)
	}

	// 反向：错误 verifier 必须仍被拒绝（证明 PKCE 真的在比较，而非恒真）。
	otherVerifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("other verifier: %v", err)
	}
	// 第二次授权换一个平台：同平台已有 ACTIVE 授权时 CreateGrant 按契约 409
	// （private.yaml#postPluginAuthorization），本用例只验证错误 verifier 被拒。
	secondGrant, err := service.CreateGrant(env.ctx, actor, "QOJ", challenge, "userscript", "0.1.5", "")
	if err != nil {
		t.Fatalf("second CreateGrant: %v", err)
	}
	secondClaim, err := service.Claim(env.ctx, secondGrant.ClaimCode)
	if err != nil {
		t.Fatalf("second Claim: %v", err)
	}
	if _, err := service.Exchange(env.ctx,
		app.TokenRequest{Code: secondClaim.Code, CodeVerifier: otherVerifier}); !errors.Is(err, app.ErrPluginCodeInvalid) {
		t.Fatalf("wrong verifier error = %v，want ErrPluginCodeInvalid", err)
	}
}
