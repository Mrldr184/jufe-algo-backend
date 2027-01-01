//go:build integration

package app_test

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
)

// TestIntegrationOJDStatisticsBoundMatchesEffectiveBound locks F-6: OJD statistics、
// 统一 overview 与 effective-bound 规则在真实行上一致。
func TestIntegrationOJDStatisticsBoundMatchesEffectiveBound(t *testing.T) {
	env := w3bOpen(t)
	user, now, uid := w3bUserA, w3bT0, uuid.MustParse(w3bUserA)
	actor := w3bStudent(user)
	w3bCreate(t, env, actor, "CODEFORCES", "bound_cf")
	w3bSeedPluginAccount(t, env, user, "QOJ", "legacy_qoj")
	w3bSeedPluginAccount(t, env, user, "ATCODER", "legacy_atcoder")
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, $4)`, uuid.New(), uid, now.Add(24*time.Hour), now.Add(-time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'ATCODER', 'ACTIVE', 'oj.sync', $3, $4)`, uuid.New(), uid, now.Add(-time.Hour), now.Add(-2*time.Hour))

	accounts := repo.NewAccountRepoWithClock(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	}, clock.NewFixed(now))
	want := []string{"CODEFORCES", "LUOGU"}
	direct, err := accounts.ListBoundPlatforms(env.ctx, user)
	if err != nil || !slices.Equal(direct, want) {
		t.Fatalf("ListBoundPlatforms = %v err=%v, want %v", direct, err, want)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ojd := ojdata.New(ojdata.Deps{
		Pool: env.pool, Clock: clock.NewFixed(now), IDs: ids.New(clock.System{}),
		Tx: env.database, Logger: logger, BoundPlatforms: accounts,
	})
	rows, err := ojd.Statistics.Platforms(env.ctx, ojdataapp.Principal{UserID: user, Role: "STUDENT"}, user)
	if err != nil || len(rows) != len(ojcatalog.Codes()) {
		t.Fatalf("statistics rows = %d err=%v, want %d", len(rows), err, len(ojcatalog.Codes()))
	}
	statsBound := make([]string, 0, len(want))
	wantSet := map[string]bool{"CODEFORCES": true, "LUOGU": true}
	for _, row := range rows {
		if row.Bound != wantSet[row.Platform] {
			t.Errorf("statistics %s bound = %v, want %v", row.Platform, row.Bound, wantSet[row.Platform])
		}
		if row.Bound {
			statsBound = append(statsBound, row.Platform)
		} else if row.Solved != nil || row.ACSubmits != nil || row.Submits != nil {
			t.Errorf("unbound statistics row %s must have nil metrics, got %v/%v/%v", row.Platform, row.Solved, row.ACSubmits, row.Submits)
		}
	}
	if !slices.Equal(statsBound, want) {
		t.Fatalf("OJD statistics bound set = %v, want %v", statsBound, want)
	}
	overview, err := app.NewSyncOverviewService(repo.NewOverviewRepo(env.pool), nil, env.clock).Overview(env.ctx, actor)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	overviewBound := make([]string, 0, len(want))
	for _, row := range overview.Items {
		if row.Bound {
			overviewBound = append(overviewBound, row.Platform)
		}
	}
	if !slices.Equal(overviewBound, want) || overview.BoundCount != len(want) {
		t.Fatalf("overview bound set/count = %v/%d, want %v/%d", overviewBound, overview.BoundCount, want, len(want))
	}
}

func assertUnbindRolledBack(t *testing.T, env *w3bEnv, userID, platform string) {
	t.Helper()
	w3uWantCounts(t, "rollback ojdata", userID, platform, w3uOJDCounts(t, env, userID, platform), 1)
	w3uWantCounts(t, "rollback plugin", userID, platform, w3uPluginCounts(t, env, userID, platform), 1)
	if w3bCountAccount(t, env, userID, platform) != 1 || w3bCountState(t, env, userID, platform) != 1 {
		t.Fatal("rollback: platform_accounts/sync_states 必须各保留 1 行")
	}
}

// TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenPluginDeleteFails locks F-6:
// purger 已清 OJD、前面的插件删除已执行后授权删除被 trigger 拒绝，整体回滚且不写审计。
func TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenPluginDeleteFails(t *testing.T) {
	env := w3bOpen(t)
	user, platform := w3bUserA, "LUOGU"
	w3bSeedPluginAccount(t, env, user, platform, "rollback_plugin")
	w3uSeedPlugin(t, env, user, platform)
	w3uSeedOJD(t, env, user, platform, w3uSeedContest(t, env, platform))
	w3bExec(t, env, `CREATE FUNCTION oj.w3_fail_plugin_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected plugin delete failure'; END $$`)
	w3bExec(t, env, `CREATE TRIGGER w3_fail_plugin_delete BEFORE DELETE ON oj.plugin_authorizations
		FOR EACH ROW EXECUTE FUNCTION oj.w3_fail_plugin_delete()`)
	purger, writer := &w3uPurger{pool: env.pool}, &recordingAuditWriter{}
	service := w3bReopenService(t, env, purger, nil, writer)
	if err := service.UnbindPlatform(env.ctx, w3bStudent(user), platform); err == nil {
		t.Fatal("UnbindPlatform succeeded despite injected plugin delete failure")
	}
	if purger.calls != 1 || writer.Len() != 0 {
		t.Fatalf("purger=%d audit=%d, want 1/0", purger.calls, writer.Len())
	}
	assertUnbindRolledBack(t, env, user, platform)
}

// TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenAccountDeleteFails: 最后一步删账号被拒
// （此时 purger、插件表与 sync_states 已删）也必须全部回滚。
func TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenAccountDeleteFails(t *testing.T) {
	env := w3bOpen(t)
	user, platform := w3bUserA, "LUOGU"
	w3bSeedPluginAccount(t, env, user, platform, "rollback_account")
	w3uSeedPlugin(t, env, user, platform)
	w3uSeedOJD(t, env, user, platform, w3uSeedContest(t, env, platform))
	w3bExec(t, env, `CREATE FUNCTION oj.w3_fail_account_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected account delete failure'; END $$`)
	w3bExec(t, env, `CREATE TRIGGER w3_fail_account_delete BEFORE DELETE ON oj.platform_accounts
		FOR EACH ROW EXECUTE FUNCTION oj.w3_fail_account_delete()`)
	purger, writer := &w3uPurger{pool: env.pool}, &recordingAuditWriter{}
	service := w3bReopenService(t, env, purger, nil, writer)
	if err := service.UnbindPlatform(env.ctx, w3bStudent(user), platform); err == nil {
		t.Fatal("UnbindPlatform succeeded despite injected account delete failure")
	}
	if purger.calls != 1 || writer.Len() != 0 {
		t.Fatalf("purger=%d audit=%d, want 1/0", purger.calls, writer.Len())
	}
	assertUnbindRolledBack(t, env, user, platform)
}
