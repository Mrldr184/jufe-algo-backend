//go:build integration

package app_test

// 端到端（app 层，真 PostgreSQL）：授权码 → claim → PKCE token 交换；锁定
// pluginFromRow 必须带回 Challenge/CodeHash/ClaimCodeHash。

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
	// claim/activate SQL filters on DB now(); align the injected clock with real time.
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
	if grant.Authorization.Challenge != challenge || grant.Authorization.CodeHash == "" || grant.Authorization.ClaimCodeHash == "" {
		t.Fatalf("CreateGrant grant = %+v, want challenge + hashes", grant.Authorization)
	}
	claim, err := service.Claim(env.ctx, grant.ClaimCode)
	if err != nil || claim.Challenge != challenge {
		t.Fatalf("Claim = %+v err=%v, want challenge %q", claim, err, challenge)
	}
	codeHash := domain.HashSecret(claim.Code)
	pending, err := pluginRepo.ByCodeHash(env.ctx, codeHash)
	if err != nil {
		t.Fatalf("ByCodeHash: %v", err)
	}
	if pending.Challenge != challenge || pending.CodeHash != codeHash || pending.ClaimCodeHash != domain.HashSecret(grant.ClaimCode) {
		t.Fatalf("pending = %+v, want challenge and both hashes", pending)
	}
	token, err := service.Exchange(env.ctx, app.TokenRequest{Code: claim.Code, CodeVerifier: verifier})
	if err != nil || token.Token == "" || token.Scope != domain.PluginScope || !token.ExpiresAt.After(env.clock.Now()) {
		t.Fatalf("Exchange = %+v err=%v, want token+scope+future expiry", token, err)
	}
	authenticated, err := service.Authenticate(env.ctx, token.Token)
	if err != nil || authenticated.Status != "ACTIVE" || authenticated.Platform != "LUOGU" {
		t.Fatalf("Authenticate = %+v err=%v, want ACTIVE/LUOGU", authenticated, err)
	}

	otherVerifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("other verifier: %v", err)
	}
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
		t.Fatalf("wrong verifier error = %v, want ErrPluginCodeInvalid", err)
	}
}
