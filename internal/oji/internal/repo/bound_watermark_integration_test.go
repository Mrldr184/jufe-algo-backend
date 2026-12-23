//go:build integration

package repo_test

// 绑定关系（bound）与数据新鲜度（last_success_at / data_synced_at）的真实 PostgreSQL 回归：
//   · bound = 有「可同步的账号」：服务端绑定（oj.platform_accounts），或 ACTIVE 且未撤销、
//     未过期的插件授权（oj.plugin_authorizations）；PENDING / REVOKED / 已过期 /
//     expires_at 为 NULL 的授权都不算（《用户与登录》）；
//   · 绑定页 last_success_at = max(oj.sync_states.last_success_at, 最近一次 SUCCEEDED
//     插件 run 的 finished_at)；两个方向都由真实 SQL 决定（《任务》）；
//   · 解绑删掉插件运行行后，全站水位回落到服务端水位（《用户与登录》）。
//
// 运行：JUFE_TEST_POSTGRES_DSN=... go test -p 1 -tags=integration ./internal/oji/internal/repo/ -run Bound

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/test/testutil"
)

// boundNoopPurger 满足 app.DataPurger：本用例只验证 OJI 的绑定/水位清理，OJD 事实清理由
// OJD 自己的 L3 用例覆盖。
type boundNoopPurger struct{}

func (boundNoopPurger) PurgePlatformData(context.Context, string, string) (int64, error) {
	return 0, nil
}

// boundAuthFixture 是一条插件授权夹具（时间都相对 now；nil 表示 NULL）。
type boundAuthFixture struct {
	platform  string
	status    string
	expiresAt *time.Time
	revokedAt *time.Time
}

func boundTime(value time.Time) *time.Time { return &value }

// insertBoundAccount 写一条服务端绑定（uuid 由测试生成；ojdata 无跨 schema FK）。
func insertBoundAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID, platform, username string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, 1, now())`, id, userID, platform, username); err != nil {
		t.Fatalf("insert platform account %s: %v", platform, err)
	}
	return id
}

// insertBoundSyncState 写一条同步状态；lastSuccess=nil 表示从未成功。
func insertBoundSyncState(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	userID, platform string, lastSuccess *time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.sync_states (user_id, platform, mode, status, last_success_at)
		VALUES ($1::uuid, $2, 'PLUGIN', 'IDLE', $3)`, userID, platform, lastSuccess); err != nil {
		t.Fatalf("insert sync state %s: %v", platform, err)
	}
}

// insertPluginAuthorization 写一条插件授权；expiresAt=nil 复现「ACTIVE 但没有过期时间」。
func insertPluginAuthorization(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	userID, platform, status string, expiresAt, revokedAt *time.Time) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, revoked_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, 'oj.sync', $5, $6)`,
		id, userID, platform, status, expiresAt, revokedAt); err != nil {
		t.Fatalf("insert plugin authorization %s/%s: %v", platform, status, err)
	}
	return id
}

// insertPluginRun 写一条插件同步运行审计行；finishedAt=nil 表示仍在运行。
func insertPluginRun(t *testing.T, ctx context.Context, pool *pgxpool.Pool,
	userID, platform, authorizationID, status string, finishedAt *time.Time) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status, finished_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6)`,
		id, authorizationID, userID, platform, status, finishedAt); err != nil {
		t.Fatalf("insert plugin run %s/%s: %v", platform, status, err)
	}
	return id
}

// TestIntegrationBoundPlatformsSQLPredicates：真实表上只有「可同步」的账号算 bound。
func TestIntegrationBoundPlatformsSQLPredicates(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI bound relation")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepo.DBTX { return pool })

	now := time.Now().UTC()
	future := now.Add(24 * time.Hour)
	past := now.Add(-time.Second)
	revokedAt := now.Add(-time.Hour)
	seed := func(accountPlatforms []string, authorizations []boundAuthFixture) string {
		user := uuid.NewString()
		for _, platform := range accountPlatforms {
			// username 是 (platform, lower(username)) 全局唯一：每个用例独立 user，
			// 用户名也必须带 user 后缀，否则跨用例的 QOJ/LUOGU 种子会撞唯一键。
			insertBoundAccount(t, ctx, pool, user, platform, "bound_"+platform+"_"+user)
		}
		for _, auth := range authorizations {
			insertPluginAuthorization(t, ctx, pool, user, auth.platform, auth.status, auth.expiresAt, auth.revokedAt)
		}
		return user
	}

	cases := []struct {
		name string
		user string
		want []string
	}{
		{"server account only", seed([]string{"CODEFORCES"}, nil), []string{"CODEFORCES"}},
		{"live plugin authorization only is bound",
			seed(nil, []boundAuthFixture{{"LUOGU", "ACTIVE", &future, nil}}), []string{"LUOGU"}},
		{"legacy plugin account does not add bound next to a live authorization",
			seed([]string{"QOJ"}, []boundAuthFixture{{"LUOGU", "ACTIVE", &future, nil}}), []string{"LUOGU"}},
		{"plugin historical account alone is not bound",
			seed([]string{"QOJ"}, nil), []string{}},
		{"catalogue order for multiple live authorizations",
			seed([]string{"CODEFORCES"}, []boundAuthFixture{{"QOJ", "ACTIVE", &future, nil}, {"LUOGU", "ACTIVE", &future, nil}}),
			[]string{"CODEFORCES", "LUOGU", "QOJ"}},
		{"pending authorization is not bound",
			seed(nil, []boundAuthFixture{{"LUOGU", "PENDING", &future, nil}}), []string{}},
		{"revoked authorization is not bound",
			seed(nil, []boundAuthFixture{{"LUOGU", "REVOKED", &future, &revokedAt}}), []string{}},
		{"revoked_at without a status flip is not bound",
			seed(nil, []boundAuthFixture{{"LUOGU", "ACTIVE", &future, &revokedAt}}), []string{}},
		{"expired authorization is not bound",
			seed(nil, []boundAuthFixture{{"LUOGU", "ACTIVE", &past, nil}}), []string{}},
		{"active authorization without expiry fails closed",
			seed(nil, []boundAuthFixture{{"LUOGU", "ACTIVE", nil, nil}}), []string{}},
		{"same platform from both sources counts once",
			seed([]string{"LUOGU"}, []boundAuthFixture{{"LUOGU", "ACTIVE", &future, nil}}), []string{"LUOGU"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := accounts.ListBoundPlatforms(ctx, tc.user)
			if err != nil {
				t.Fatalf("ListBoundPlatforms: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ListBoundPlatforms = %v，want %v", got, tc.want)
			}
		})
	}
}

// TestIntegrationSyncStateWatermarkPicksLaterSource：绑定页水位取服务端与插件的较晚者，
// 且只认 SUCCEEDED 的插件运行行。
func TestIntegrationSyncStateWatermarkPicksLaterSource(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI binding sync watermark")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepo.DBTX { return pool })

	base := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	future := base.Add(24 * time.Hour)
	user := uuid.NewString()
	insertBoundAccount(t, ctx, pool, user, "LUOGU", "w3_luogu_watermark")
	serverAt := base.Add(-2 * time.Hour)
	insertBoundSyncState(t, ctx, pool, user, "LUOGU", &serverAt)
	authID := insertPluginAuthorization(t, ctx, pool, user, "LUOGU", "ACTIVE", &future, nil)
	insertPluginRun(t, ctx, pool, user, "LUOGU", authID, "SUCCEEDED", boundTime(base))
	// 失败 / 未完成的行即使时间更晚也不能抬高水位。
	insertPluginRun(t, ctx, pool, user, "LUOGU", authID, "FAILED", boundTime(base.Add(3*time.Hour)))
	insertPluginRun(t, ctx, pool, user, "LUOGU", authID, "RUNNING", nil)

	state, err := accounts.GetSyncState(ctx, user, "LUOGU")
	if err != nil {
		t.Fatalf("GetSyncState(LUOGU): %v", err)
	}
	if state.LastSuccessAt == nil || !state.LastSuccessAt.Equal(base) {
		t.Fatalf("插件晚于服务端时 last_success_at = %v，want %v", state.LastSuccessAt, base)
	}

	// 服务端更晚时取服务端（max 的另一个方向）。
	updated := base.Add(time.Hour)
	if _, err := pool.Exec(ctx, `
		UPDATE oj.sync_states SET last_success_at = $3
		WHERE user_id = $1::uuid AND platform = $2`, user, "LUOGU", updated); err != nil {
		t.Fatalf("update sync state: %v", err)
	}
	state, err = accounts.GetSyncState(ctx, user, "LUOGU")
	if err != nil {
		t.Fatalf("GetSyncState(LUOGU) after server time: %v", err)
	}
	if state.LastSuccessAt == nil || !state.LastSuccessAt.Equal(updated) {
		t.Fatalf("服务端晚于插件时 last_success_at = %v，want %v", state.LastSuccessAt, updated)
	}

	// 从未成功：没有插件运行、sync_states.last_success_at 为 NULL → nil。
	insertBoundAccount(t, ctx, pool, user, "QOJ", "w3_qoj_watermark")
	insertBoundSyncState(t, ctx, pool, user, "QOJ", nil)
	qoj, err := accounts.GetSyncState(ctx, user, "QOJ")
	if err != nil {
		t.Fatalf("GetSyncState(QOJ): %v", err)
	}
	if qoj.LastSuccessAt != nil {
		t.Fatalf("从未成功同步的绑定 last_success_at 必须为 nil，got=%v", qoj.LastSuccessAt)
	}
}

// TestIntegrationUnbindDropsPluginRunsAndWatermarkFallsBack：解绑删掉插件运行行后，
// 全站水位回落到服务端水位；绑定关系与同步状态一并消失。
func TestIntegrationUnbindDropsPluginRunsAndWatermarkFallsBack(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI unbind watermark fallback")
	pool, dsn := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()
	database := newDatabase(t, dsn)
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepo.DBTX {
		return database.Querier(ctx)
	})
	reader := repo.NewSyncStateReader(pool)

	base := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	future := base.Add(24 * time.Hour)

	// 水位下限：另一个用户的服务端成功同步。
	floorUser := uuid.NewString()
	floorAt := base.Add(-5 * time.Hour)
	insertBoundAccount(t, ctx, pool, floorUser, "CODEFORCES", "watermark_floor")
	insertBoundSyncState(t, ctx, pool, floorUser, "CODEFORCES", &floorAt)

	// 目标用户：服务端水位 + 更晚的插件成功运行。
	user := uuid.NewString()
	accountID := insertBoundAccount(t, ctx, pool, user, "QOJ", "watermark_target")
	serverAt := base.Add(-time.Hour)
	insertBoundSyncState(t, ctx, pool, user, "QOJ", &serverAt)
	authID := insertPluginAuthorization(t, ctx, pool, user, "QOJ", "ACTIVE", &future, nil)
	insertPluginRun(t, ctx, pool, user, "QOJ", authID, "SUCCEEDED", boundTime(base))

	before, err := reader.GlobalLastSuccessAt(ctx)
	if err != nil {
		t.Fatalf("GlobalLastSuccessAt before unbind: %v", err)
	}
	if before == nil || !before.Equal(base) {
		t.Fatalf("解绑前全站水位 = %v，want 插件 run 时间 %v", before, base)
	}

	service := app.NewService(accounts, database, clock.NewFixed(base), ids.New(clock.System{}),
		boundNoopPurger{}, nil, nil, nil)
	actor := authz.Principal{UserID: user, Role: authz.RoleStudent}
	if err := service.Unbind(ctx, actor, accountID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}

	after, err := reader.GlobalLastSuccessAt(ctx)
	if err != nil {
		t.Fatalf("GlobalLastSuccessAt after unbind: %v", err)
	}
	if after == nil || !after.Equal(floorAt) {
		t.Fatalf("解绑后全站水位 = %v，want 回落到服务端水位 %v（插件 run 已删除）", after, floorAt)
	}

	bound, err := accounts.ListBoundPlatforms(ctx, user)
	if err != nil {
		t.Fatalf("ListBoundPlatforms after unbind: %v", err)
	}
	if len(bound) != 0 {
		t.Fatalf("解绑后仍 bound=%v，want 空（绑定与授权都已删除）", bound)
	}
	if _, err := accounts.GetSyncState(ctx, user, "QOJ"); !errors.Is(err, app.ErrAccountNotFound) {
		t.Fatalf("解绑后 GetSyncState = %v，want ErrAccountNotFound", err)
	}
	var runs int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM oj.plugin_sync_runs WHERE user_id = $1::uuid`, user).Scan(&runs); err != nil {
		t.Fatalf("count plugin runs: %v", err)
	}
	if runs != 0 {
		t.Fatalf("解绑后 plugin_sync_runs = %d，want 0（《用户与登录》 同事务清理插件四表）", runs)
	}
}
