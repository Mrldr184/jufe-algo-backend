package app_test

// 插件同步上报账号的兼容与失效授权边界：旧插件不清空已记录值；失效授权不能写。

import (
	"context"
	"errors"
	"testing"

	"jufe-algo/internal/oji/app"
)

func TestPluginSyncCreateWithoutAccountKeepsRecordedAccount(t *testing.T) {
	for _, account := range []string{"", "   "} {
		t.Run("account="+account, func(t *testing.T) {
			store := newFakeSyncStore()
			authRow := syncAuthorization()
			authRow.Account = "123456"
			auth := &fakeSyncAuth{row: authRow}
			if _, err := newPluginSyncService(store, auth, &fakePageIngest{}).
				Create(context.Background(), syncAccountInput("LUOGU", "request-legacy-recorded-0001", account)); err != nil {
				t.Fatalf("Create with recorded account and empty report: %v", err)
			}
			if auth.row.Account != "123456" || len(auth.recordCalls) != 0 || len(store.sessions) != 1 {
				t.Fatalf("stored=%q record=%v sessions=%d, want recorded untouched/1",
					auth.row.Account, auth.recordCalls, len(store.sessions))
			}
		})
	}
}

func TestPluginSyncCreateRejectsAccountForInactiveAuthorization(t *testing.T) {
	past := syncNow.Add(-1)
	cases := []struct {
		name   string
		mutate func(*app.PluginAuthorization)
	}{
		{"pending", func(a *app.PluginAuthorization) { a.Status = "PENDING"; a.ExpiresAt = nil }},
		{"expired", func(a *app.PluginAuthorization) { a.ExpiresAt = &past }},
		{"revoked", func(a *app.PluginAuthorization) { a.Status = "REVOKED"; a.RevokedAt = &past }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeSyncStore()
			row := syncAuthorization()
			tc.mutate(&row)
			auth := &fakeSyncAuth{row: row}
			_, err := newPluginSyncService(store, auth, &fakePageIngest{}).
				Create(context.Background(), syncAccountInput("LUOGU", "request-inactive-0001", "123456"))
			if !errors.Is(err, app.ErrPluginSyncAuthorizationInvalid) {
				t.Fatalf("err = %v, want ErrPluginSyncAuthorizationInvalid", err)
			}
			if auth.row.Account != "" || len(auth.recordCalls) != 0 || len(store.sessions) != 0 {
				t.Fatalf("inactive authorization accepted account: stored=%q record=%v sessions=%d",
					auth.row.Account, auth.recordCalls, len(store.sessions))
			}
		})
	}
}
