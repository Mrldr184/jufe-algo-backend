package app_test

// 插件同步上报 OJ 账号标识：首次记录、同账号幂等、异账号 422、非法 400；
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
	grant, err := newPluginSyncService(store, auth, &fakePageIngest{}).
		Create(context.Background(), syncAccountInput("LUOGU", "request-account-0001", "  123456  "))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !grant.Created || len(store.sessions) != 1 || auth.row.Account != "123456" ||
		len(auth.recordCalls) != 1 || auth.recordCalls[0] != "123456" {
		t.Fatalf("grant=%+v sessions=%d stored=%q record=%v, want created + trimmed 123456",
			grant, len(store.sessions), auth.row.Account, auth.recordCalls)
	}
}

func TestPluginSyncCreateWithoutAccountKeepsLegacyBehavior(t *testing.T) {
	for _, account := range []string{"", "   "} {
		t.Run("account="+account, func(t *testing.T) {
			store := newFakeSyncStore()
			auth := &fakeSyncAuth{row: syncAuthorization()}
			if _, err := newPluginSyncService(store, auth, &fakePageIngest{}).
				Create(context.Background(), syncAccountInput("LUOGU", "request-legacy-0001", account)); err != nil {
				t.Fatalf("Create without account: %v", err)
			}
			if auth.row.Account != "" || len(auth.recordCalls) != 0 || len(store.sessions) != 1 {
				t.Fatalf("stored=%q record=%v sessions=%d, want untouched/1",
					auth.row.Account, auth.recordCalls, len(store.sessions))
			}
		})
	}
}

func TestPluginSyncCreateAcceptsSameAccountIgnoringCase(t *testing.T) {
	store := newFakeSyncStore()
	authRow := syncAuthorization()
	authRow.Platform, authRow.Account = "QOJ", "Alice"
	auth := &fakeSyncAuth{row: authRow}
	if _, err := newPluginSyncService(store, auth, &fakePageIngest{}).
		Create(context.Background(), syncAccountInput("QOJ", "request-account-0002", "alice")); err != nil {
		t.Fatalf("Create equivalent account: %v", err)
	}
	if auth.row.Account != "Alice" || len(auth.recordCalls) != 0 {
		t.Fatalf("stored=%q record=%v, want original casing preserved and no rewrite", auth.row.Account, auth.recordCalls)
	}
}

func TestPluginSyncCreateRejectsDifferentAccount(t *testing.T) {
	store := newFakeSyncStore()
	authRow := syncAuthorization()
	authRow.Account = "123456"
	auth := &fakeSyncAuth{row: authRow}
	_, err := newPluginSyncService(store, auth, &fakePageIngest{}).
		Create(context.Background(), syncAccountInput("LUOGU", "request-account-0003", "654321"))
	if !errors.Is(err, app.ErrPluginSyncAccountConflict) {
		t.Fatalf("err = %v, want ErrPluginSyncAccountConflict", err)
	}
	if payload := problem.FromError(err); payload.Status != 422 || payload.Code != problem.Unprocessable {
		t.Fatalf("payload = %d/%s, want 422/UNPROCESSABLE", payload.Status, payload.Code)
	}
	if auth.row.Account != "123456" || len(store.sessions) != 0 {
		t.Fatalf("stored=%q sessions=%d, want unchanged/0", auth.row.Account, len(store.sessions))
	}
}

func TestPluginSyncCreateSurfacesConcurrentAccountConflict(t *testing.T) {
	store := newFakeSyncStore()
	auth := &fakeSyncAuth{row: syncAuthorization(), recordErr: app.ErrPluginSyncAccountConflict}
	_, err := newPluginSyncService(store, auth, &fakePageIngest{}).
		Create(context.Background(), syncAccountInput("LUOGU", "request-account-0004", "123456"))
	if !errors.Is(err, app.ErrPluginSyncAccountConflict) || len(store.sessions) != 0 {
		t.Fatalf("err=%v sessions=%d, want conflict with 0 sessions", err, len(store.sessions))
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
			_, err := newPluginSyncService(store, auth, &fakePageIngest{}).
				Create(context.Background(), syncAccountInput(tc.platform, "request-invalid-0001", tc.account))
			if err == nil {
				t.Fatal("invalid account must be rejected")
			}
			if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
				t.Fatalf("payload = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
			}
			if len(store.sessions) != 0 || len(auth.recordCalls) != 0 || auth.row.Account != "" {
				t.Fatalf("invalid account side effects: sessions=%d record=%v stored=%q",
					len(store.sessions), auth.recordCalls, auth.row.Account)
			}
		})
	}
}
