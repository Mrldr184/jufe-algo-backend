package app_test

// 插件授权用例的时钟口径：一次 CreateGrant / Exchange 内 ActiveExists、
// ActiveExistsExcept 与 Activate 使用同一个注入的 now，避免过期边界在
// 「预检 / 守卫 / 过期时间」之间漂移。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
)

type fakeAuthStore struct {
	app.PluginStore

	activeExists    bool
	activeCalls     []time.Time
	inserted        app.PluginAuthorization
	insertCalls     int
	pending         app.PluginAuthorization
	activateErr     error
	activateNow     time.Time
	activateExpires time.Time
	activateCalls   int
	blocked         bool
	exceptCalls     []time.Time
}

func (s *fakeAuthStore) LockSlot(context.Context, string, string) error { return nil }

func (s *fakeAuthStore) ActiveExists(_ context.Context, _, _ string, now time.Time) (bool, error) {
	s.activeCalls = append(s.activeCalls, now)
	return s.activeExists, nil
}

func (s *fakeAuthStore) Insert(_ context.Context, in app.PluginAuthorization) (app.PluginAuthorization, error) {
	s.insertCalls++
	s.inserted = in
	return in, nil
}

func (s *fakeAuthStore) ByCodeHash(context.Context, string) (app.PluginAuthorization, error) {
	return s.pending, nil
}

func (s *fakeAuthStore) Activate(_ context.Context, _ string, _ string, _ string, _ string, _ string, _ string,
	expiresAt, now time.Time) (app.PluginAuthorization, error) {
	s.activateCalls++
	s.activateNow = now
	s.activateExpires = expiresAt
	if s.activateErr != nil {
		return app.PluginAuthorization{}, s.activateErr
	}
	return app.PluginAuthorization{
		ID: s.pending.ID, UserID: s.pending.UserID, Platform: s.pending.Platform,
		Status: domain.AuthStatusActive, Scope: domain.PluginScope, ExpiresAt: &expiresAt,
	}, nil
}

func (s *fakeAuthStore) ActiveExistsExcept(_ context.Context, _, _, _ string, now time.Time) (bool, error) {
	s.exceptCalls = append(s.exceptCalls, now)
	return s.blocked, nil
}

func newAuthNowService(store *fakeAuthStore, now time.Time) *app.PluginAuthService {
	return app.NewPluginAuthService(store, fakeTxRunner{}, fakeClock{now: now},
		&fakeIDs{next: uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0000000a0101")}, nil, testLogger())
}

func TestCreateGrantUsesSameNowForActiveExistsAndCodeExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := &fakeAuthStore{}
	service := newAuthNowService(store, now)
	actor := authz.Principal{UserID: auditUserID, Role: authz.RoleStudent}

	if _, err := service.CreateGrant(context.Background(), actor, "LUOGU",
		domain.PKCEChallenge("verifier"), "userscript", "0.4.5", domain.PluginRiskVersion); err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	if len(store.activeCalls) != 1 || !store.activeCalls[0].Equal(now) {
		t.Fatalf("ActiveExists now calls = %v, want [%s]", store.activeCalls, now)
	}
	if store.insertCalls != 1 || store.inserted.CodeExpiresAt == nil ||
		!store.inserted.CodeExpiresAt.Equal(now.Add(domain.PluginCodeTTL)) {
		t.Fatalf("inserted code_expires_at = %v calls=%d, want %s",
			store.inserted.CodeExpiresAt, store.insertCalls, now.Add(domain.PluginCodeTTL))
	}

	store = &fakeAuthStore{activeExists: true}
	service = newAuthNowService(store, now)
	if _, err := service.CreateGrant(context.Background(), actor, "LUOGU",
		domain.PKCEChallenge("verifier"), "userscript", "0.4.5", ""); !errors.Is(err, app.ErrPluginAuthorizationActive) {
		t.Fatalf("CreateGrant with live grant err = %v, want ErrPluginAuthorizationActive", err)
	}
	if len(store.activeCalls) != 1 || !store.activeCalls[0].Equal(now) || store.insertCalls != 0 {
		t.Fatalf("blocked CreateGrant now=%v inserts=%d, want [%s]/0", store.activeCalls, store.insertCalls, now)
	}
}

func TestExchangeUsesSameNowForActivateAndConflictCheck(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	verifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	pending := app.PluginAuthorization{
		ID: "0192f0c4-7a3b-7c4d-8e9f-0000000a0102", UserID: auditUserID, Platform: "LUOGU",
		Status: domain.AuthStatusPending, Challenge: domain.PKCEChallenge(verifier),
	}
	request := app.TokenRequest{Code: "one-time-code", CodeVerifier: verifier}

	store := &fakeAuthStore{pending: pending}
	if _, err := newAuthNowService(store, now).Exchange(context.Background(), request); err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if store.activateCalls != 1 || !store.activateNow.Equal(now) ||
		!store.activateExpires.Equal(now.Add(domain.PluginTokenTTL)) {
		t.Fatalf("Activate now=%s expires=%s, want %s/%s",
			store.activateNow, store.activateExpires, now, now.Add(domain.PluginTokenTTL))
	}

	store = &fakeAuthStore{pending: pending, activateErr: app.ErrPluginCodeInvalid, blocked: true}
	if _, err := newAuthNowService(store, now).Exchange(context.Background(), request); !errors.Is(err, app.ErrPluginAuthorizationActive) {
		t.Fatalf("blocked Exchange err = %v, want ErrPluginAuthorizationActive", err)
	}
	if len(store.exceptCalls) != 1 || !store.exceptCalls[0].Equal(now) ||
		!store.activateNow.Equal(now) || store.activateCalls != 1 {
		t.Fatalf("blocked Exchange calls=%d now=%v except=%v, want one call at %s",
			store.activateCalls, store.activateNow, store.exceptCalls, now)
	}

	store = &fakeAuthStore{pending: pending, activateErr: app.ErrPluginCodeInvalid}
	if _, err := newAuthNowService(store, now).Exchange(context.Background(), request); !errors.Is(err, app.ErrPluginCodeInvalid) {
		t.Fatalf("invalid code Exchange err = %v, want ErrPluginCodeInvalid", err)
	}
	if len(store.exceptCalls) != 1 || !store.exceptCalls[0].Equal(now) {
		t.Fatalf("invalid code Exchange except now = %v, want [%s]", store.exceptCalls, now)
	}
}
