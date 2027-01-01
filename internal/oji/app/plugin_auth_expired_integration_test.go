//go:build integration

package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/internal/platform/problem"
)

// TestIntegrationExpiredPluginAuthorizationDoesNotBlockReauthorization locks the
// cleanup rule: an expired but unrevoked ACTIVE row stays in the table and projects
// as EXPIRED, yet neither CreateGrant nor Exchange is blocked by it. A live ACTIVE
// row still blocks a new grant with 409 ALREADY_EXISTS.
func TestIntegrationExpiredPluginAuthorizationDoesNotBlockReauthorization(t *testing.T) {
	env := w3bOpen(t)
	now := time.Now().UTC()
	env.clock.now = now
	pluginRepo := repo.NewPluginRepo(env.pool)
	service := app.NewPluginAuthService(pluginRepo, env.database, env.clock, &w3bIDs{}, nil, testLogger())
	actor := w3bStudent(w3bUserA)
	userUUID := uuid.MustParse(w3bUserA)

	oldID := uuid.New()
	expiredAt := now.Add(-time.Hour)
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at, account, created_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, '111111', $4)`,
		oldID, userUUID, expiredAt, now.Add(-90*24*time.Hour))

	verifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	challenge := domain.PKCEChallenge(verifier)
	grant, err := service.CreateGrant(env.ctx, actor, "LUOGU", challenge, "userscript", "0.4.5", "")
	if err != nil {
		t.Fatalf("CreateGrant with expired ACTIVE row: %v, want success", err)
	}
	oldRow, err := pluginRepo.GetByID(env.ctx, oldID.String())
	if err != nil {
		t.Fatalf("load old authorization: %v", err)
	}
	if oldRow.Status != "ACTIVE" || oldRow.RevokedAt != nil ||
		domain.EffectiveAuthorizationStatus(oldRow, now) != domain.AuthStatusExpired {
		t.Fatalf("old row after CreateGrant = %+v effective=%s, want raw ACTIVE/EXPIRED and untouched",
			oldRow, domain.EffectiveAuthorizationStatus(oldRow, now))
	}

	claim, err := service.Claim(env.ctx, grant.ClaimCode)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	token, err := service.Exchange(env.ctx, app.TokenRequest{Code: claim.Code, CodeVerifier: verifier})
	if err != nil || token.Token == "" {
		t.Fatalf("Exchange with expired ACTIVE row = %+v err=%v, want success", token, err)
	}
	newRow, err := pluginRepo.GetByID(env.ctx, grant.Authorization.ID)
	if err != nil {
		t.Fatalf("load new authorization: %v", err)
	}
	if newRow.Status != "ACTIVE" || domain.EffectiveAuthorizationStatus(newRow, now) != domain.AuthStatusActive {
		t.Fatalf("new row after Exchange = %+v effective=%s, want ACTIVE", newRow, domain.EffectiveAuthorizationStatus(newRow, now))
	}
	oldAgain, err := pluginRepo.GetByID(env.ctx, oldID.String())
	if err != nil || oldAgain.Status != "ACTIVE" ||
		domain.EffectiveAuthorizationStatus(oldAgain, now) != domain.AuthStatusExpired {
		t.Fatalf("old row after Exchange = %+v err=%v, want kept raw ACTIVE and effective EXPIRED", oldAgain, err)
	}

	secondVerifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("second verifier: %v", err)
	}
	_, err = service.CreateGrant(env.ctx, actor, "LUOGU", domain.PKCEChallenge(secondVerifier), "userscript", "0.4.5", "")
	if !errors.Is(err, app.ErrPluginAuthorizationActive) {
		t.Fatalf("CreateGrant with live ACTIVE row err = %v, want ErrPluginAuthorizationActive", err)
	}
	if payload := problem.FromError(err); payload.Status != 409 || payload.Code != problem.AlreadyExists {
		t.Fatalf("live ACTIVE conflict = %d/%s, want 409/ALREADY_EXISTS", payload.Status, payload.Code)
	}

	// An ACTIVE row without expires_at fails closed to EXPIRED and never blocks either.
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at)
		VALUES ($1, $2, 'QOJ', 'ACTIVE', 'oj.sync', NULL)`,
		uuid.New(), userUUID)
	qojVerifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("qoj verifier: %v", err)
	}
	if _, err := service.CreateGrant(env.ctx, actor, "QOJ",
		domain.PKCEChallenge(qojVerifier), "userscript", "0.4.5", ""); err != nil {
		t.Fatalf("CreateGrant with no-expiry ACTIVE row: %v, want success", err)
	}
}
