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

// TestIntegrationOJDStatisticsBoundMatchesEffectiveBound locks F-6: the OJD
// /statistics/platforms bound set (through OJI's real ListBoundPlatforms reader),
// the unified overview and the effective-bound rule agree on real rows:
// server accounts and live authorizations are bound; plugin historical accounts and
// expired authorizations are not.
func TestIntegrationOJDStatisticsBoundMatchesEffectiveBound(t *testing.T) {
	env := w3bOpen(t)
	user := w3bUserA
	actor := w3bStudent(user)
	now := w3bT0
	w3bCreate(t, env, actor, "CODEFORCES", "bound_cf")
	w3bSeedPluginAccount(t, env, user, "QOJ", "legacy_qoj")
	w3bSeedPluginAccount(t, env, user, "ATCODER", "legacy_atcoder")
	uid := uuid.MustParse(user)
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE', 'oj.sync', $3, $4)`,
		uuid.New(), uid, now.Add(24*time.Hour), now.Add(-time.Hour))
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
		(id, user_id, platform, status, scope, expires_at, created_at)
		VALUES ($1, $2, 'ATCODER', 'ACTIVE', 'oj.sync', $3, $4)`,
		uuid.New(), uid, now.Add(-time.Hour), now.Add(-2*time.Hour))

	accounts := repo.NewAccountRepoWithClock(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	}, clock.NewFixed(now))
	want := []string{"CODEFORCES", "LUOGU"}
	direct, err := accounts.ListBoundPlatforms(env.ctx, user)
	if err != nil {
		t.Fatalf("ListBoundPlatforms: %v", err)
	}
	if !slices.Equal(direct, want) {
		t.Fatalf("ListBoundPlatforms = %v, want %v", direct, want)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ojd := ojdata.New(ojdata.Deps{
		Pool: env.pool, Clock: clock.NewFixed(now), IDs: ids.New(clock.System{}),
		TxRunner: env.database, Logger: logger, BoundPlatforms: accounts,
	})
	rows, err := ojd.Statistics.Platforms(env.ctx, ojdataapp.Principal{UserID: user, Role: "STUDENT"}, user)
	if err != nil {
		t.Fatalf("OJD Statistics.Platforms: %v", err)
	}
	if len(rows) != len(ojcatalog.Codes()) {
		t.Fatalf("statistics platforms = %d, want %d", len(rows), len(ojcatalog.Codes()))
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

	overview, err := app.NewSyncOverviewService(repo.NewOverviewRepo(env.pool), nil, env.clock).
		Overview(env.ctx, actor)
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

func newRollbackUnbindService(env *w3bEnv, purger app.DataPurger, writer app.AuditWriter) *app.Service {
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	})
	return app.NewService(accounts, env.database, env.clock, &w3bIDs{}, purger, nil, writer, nil)
}

func assertUnbindRolledBack(t *testing.T, env *w3bEnv, userID, platform string) {
	t.Helper()
	for name, n := range w3uOJDCounts(t, env, userID, platform) {
		if n != 1 {
			t.Fatalf("rollback: ojdata %s = %d, want 1", name, n)
		}
	}
	for name, n := range w3uPluginCounts(t, env, userID, platform) {
		if n != 1 {
			t.Fatalf("rollback: plugin %s = %d, want 1", name, n)
		}
	}
	uid := uuid.MustParse(userID)
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = $2`, uid, platform); got != 1 {
		t.Fatalf("rollback: platform_accounts = %d, want 1", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = $2`, uid, platform); got != 1 {
		t.Fatalf("rollback: sync_states = %d, want 1", got)
	}
}

// TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenPluginDeleteFails locks F-6:
// the purger has already deleted OJD facts and earlier plugin deletes (runs, sessions)
// have run when the authorization delete is rejected by a test-only trigger; the whole
// transaction must roll back, leaving no half-cleaned state and no audit row.
func TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenPluginDeleteFails(t *testing.T) {
	env := w3bOpen(t)
	user, platform := w3bUserA, "LUOGU"
	actor := w3bStudent(user)
	w3bSeedPluginAccount(t, env, user, platform, "rollback_plugin")
	w3uSeedPlugin(t, env, user, platform)
	contest := w3uSeedContest(t, env, platform)
	w3uSeedOJD(t, env, user, platform, contest)
	w3bExec(t, env, `CREATE FUNCTION oj.w3_fail_plugin_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected plugin delete failure'; END $$`)
	w3bExec(t, env, `CREATE TRIGGER w3_fail_plugin_delete BEFORE DELETE ON oj.plugin_authorizations
		FOR EACH ROW EXECUTE FUNCTION oj.w3_fail_plugin_delete()`)

	purger := &w3uPurger{pool: env.pool}
	writer := &recordingAuditWriter{}
	service := newRollbackUnbindService(env, purger, writer)
	if err := service.UnbindPlatform(env.ctx, actor, platform); err == nil {
		t.Fatal("UnbindPlatform succeeded despite injected plugin delete failure")
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d, want 1 (failure must happen after the purge)", purger.calls)
	}
	assertUnbindRolledBack(t, env, user, platform)
	if len(writer.entries) != 0 {
		t.Fatalf("failed unbind wrote %d audit rows, want 0", len(writer.entries))
	}
}

// TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenAccountDeleteFails: the last
// step (platform_accounts delete) is rejected after purger, plugin tables and
// sync_states were all deleted inside the transaction. Everything must come back.
func TestIntegrationUnbindPlatformRollsBackAfterPurgerWhenAccountDeleteFails(t *testing.T) {
	env := w3bOpen(t)
	user, platform := w3bUserA, "LUOGU"
	actor := w3bStudent(user)
	w3bSeedPluginAccount(t, env, user, platform, "rollback_account")
	w3uSeedPlugin(t, env, user, platform)
	contest := w3uSeedContest(t, env, platform)
	w3uSeedOJD(t, env, user, platform, contest)
	w3bExec(t, env, `CREATE FUNCTION oj.w3_fail_account_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'injected account delete failure'; END $$`)
	w3bExec(t, env, `CREATE TRIGGER w3_fail_account_delete BEFORE DELETE ON oj.platform_accounts
		FOR EACH ROW EXECUTE FUNCTION oj.w3_fail_account_delete()`)

	purger := &w3uPurger{pool: env.pool}
	writer := &recordingAuditWriter{}
	service := newRollbackUnbindService(env, purger, writer)
	if err := service.UnbindPlatform(env.ctx, actor, platform); err == nil {
		t.Fatal("UnbindPlatform succeeded despite injected account delete failure")
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d, want 1 (failure must happen after the purge)", purger.calls)
	}
	assertUnbindRolledBack(t, env, user, platform)
	if len(writer.entries) != 0 {
		t.Fatalf("failed unbind wrote %d audit rows, want 0", len(writer.entries))
	}
}
