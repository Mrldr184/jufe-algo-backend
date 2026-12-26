package app_test

// 插件同步开始上报 OJ 账号标识：首次记录、同账号幂等、异账号 422、非法 400；
// 缺省字段保持旧插件行为。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

func syncAccountInput(platform, requestID, account string) app.CreatePluginSyncSessionInput {
	return app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: platform, RequestID: requestID, PerPage: 20, RemoteCount: 100, Account: account,
	}
}

func TestPluginSyncCreateRecordsReportedAccount(t *testing.T) {
	store := newFakeSyncStore()
	auth := &fakeSyncAuth{row: syncAuthorization()}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	grant, err := svc.Create(context.Background(), syncAccountInput("LUOGU", "request-account-0001", "  123456  "))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !grant.Created || len(store.sessions) != 1 {
		t.Fatalf("grant = %+v, sessions=%d, want one new session", grant, len(store.sessions))
	}
	if auth.row.Account != "123456" {
		t.Fatalf("stored account = %q, want trimmed 123456", auth.row.Account)
	}
	if len(auth.recordCalls) != 1 || auth.recordCalls[0] != "123456" {
		t.Fatalf("record calls = %v, want [123456]", auth.recordCalls)
	}
}

func TestPluginSyncCreateWithoutAccountKeepsLegacyBehavior(t *testing.T) {
	for _, account := range []string{"", "   "} {
		t.Run("account="+account, func(t *testing.T) {
			store := newFakeSyncStore()
			auth := &fakeSyncAuth{row: syncAuthorization()}
			svc := newPluginSyncService(store, auth, &fakePageIngest{})

			if _, err := svc.Create(context.Background(), syncAccountInput("LUOGU", "request-legacy-0001", account)); err != nil {
				t.Fatalf("Create without account: %v", err)
			}
			if auth.row.Account != "" || len(auth.recordCalls) != 0 {
				t.Fatalf("account=%q record=%v, want untouched", auth.row.Account, auth.recordCalls)
			}
			if len(store.sessions) != 1 {
				t.Fatalf("sessions = %d, want 1", len(store.sessions))
			}
		})
	}
}

func TestPluginSyncCreateAcceptsSameAccountIgnoringCase(t *testing.T) {
	store := newFakeSyncStore()
	authRow := syncAuthorization()
	authRow.Platform = "QOJ"
	authRow.Account = "Alice"
	auth := &fakeSyncAuth{row: authRow}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	if _, err := svc.Create(context.Background(), syncAccountInput("QOJ", "request-account-0002", "alice")); err != nil {
		t.Fatalf("Create with equivalent account: %v", err)
	}
	if auth.row.Account != "Alice" {
		t.Fatalf("stored account = %q, want original casing preserved", auth.row.Account)
	}
	if len(auth.recordCalls) != 0 {
		t.Fatalf("record calls = %v, want none (already stored)", auth.recordCalls)
	}
}

func TestPluginSyncCreateRejectsDifferentAccount(t *testing.T) {
	store := newFakeSyncStore()
	authRow := syncAuthorization()
	authRow.Account = "123456"
	auth := &fakeSyncAuth{row: authRow}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	_, err := svc.Create(context.Background(), syncAccountInput("LUOGU", "request-account-0003", "654321"))
	if !errors.Is(err, app.ErrPluginSyncAccountConflict) {
		t.Fatalf("err = %v, want ErrPluginSyncAccountConflict", err)
	}
	payload := problem.FromError(err)
	if payload.Status != 422 || payload.Code != problem.Unprocessable {
		t.Fatalf("payload = %d/%s, want 422/UNPROCESSABLE", payload.Status, payload.Code)
	}
	if auth.row.Account != "123456" {
		t.Fatalf("stored account = %q, want unchanged 123456", auth.row.Account)
	}
	if len(store.sessions) != 0 {
		t.Fatalf("sessions = %d, want 0 (conflict must not create a session)", len(store.sessions))
	}
}

func TestPluginSyncCreateSurfacesConcurrentAccountConflict(t *testing.T) {
	store := newFakeSyncStore()
	auth := &fakeSyncAuth{row: syncAuthorization(), recordErr: app.ErrPluginSyncAccountConflict}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	_, err := svc.Create(context.Background(), syncAccountInput("LUOGU", "request-account-0004", "123456"))
	if !errors.Is(err, app.ErrPluginSyncAccountConflict) {
		t.Fatalf("err = %v, want ErrPluginSyncAccountConflict", err)
	}
	if len(store.sessions) != 0 {
		t.Fatalf("sessions = %d, want 0", len(store.sessions))
	}
}

func TestPluginSyncCreateRejectsInvalidAccount(t *testing.T) {
	cases := []struct{ name, platform, account string }{
		{"luogu non-digit", "LUOGU", "12a"},
		{"luogu too long", "LUOGU", strings.Repeat("1", 21)},
		{"internal space", "QOJ", "qoj user"},
		{"control char", "ATCODER", "ato\ncoder"},
		{"over max length", "ATCODER", strings.Repeat("a", 65)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeSyncStore()
			authRow := syncAuthorization()
			authRow.Platform = tc.platform
			auth := &fakeSyncAuth{row: authRow}
			svc := newPluginSyncService(store, auth, &fakePageIngest{})

			_, err := svc.Create(context.Background(), syncAccountInput(tc.platform, "request-invalid-0001", tc.account))
			if err == nil {
				t.Fatal("invalid account must be rejected")
			}
			payload := problem.FromError(err)
			if payload.Status != 400 || payload.Code != problem.InvalidArgument {
				t.Fatalf("payload = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
			}
			if len(store.sessions) != 0 || len(auth.recordCalls) != 0 || auth.row.Account != "" {
				t.Fatalf("invalid account side effects: sessions=%d record=%v stored=%q",
					len(store.sessions), auth.recordCalls, auth.row.Account)
			}
		})
	}
}
