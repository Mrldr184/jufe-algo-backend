package repo

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// SyncStateReader implements OJI's global sync-watermark read port (《任务》).
//
// It is a site-wide read-only aggregate over the two places OJI records a
// successful sync: oj.sync_states (server scrapes) and oj.plugin_sync_runs
// (browser-plugin pushes). It never touches OJD's fact tables or any other
// domain's schema. sqlc cannot infer the type of a max() aggregate and emits
// interface{}, so the repo asserts time.Time and maps SQL NULL to nil — the same
// treatment OJD's timeOrNil applies to max(submitted_at).

var _ app.SyncWatermarkReader = (*SyncStateReader)(nil)

// SyncStateReader reads oj.sync_states.
type SyncStateReader struct {
	queries *ojirepo.Queries
}

// NewSyncStateReader builds the reader around a pgx pool.
func NewSyncStateReader(pool *pgxpool.Pool) *SyncStateReader {
	return &SyncStateReader{queries: ojirepo.New(pool)}
}

// queriesFor returns the sqlc handle bound to the ambient tx, or the pool.
func (r *SyncStateReader) queriesFor(ctx context.Context) *ojirepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojirepo.New(ambient)
	}
	return r.queries
}

// GlobalLastSuccessAt returns the site-wide last successful sync instant: the
// later of the server watermark (MAX(oj.sync_states.last_success_at)) and the
// plugin watermark (MAX(oj.plugin_sync_runs.finished_at) of SUCCEEDED runs).
// Plugin platforms (LUOGU / QOJ) never update sync_states, so reading the server
// table alone would leave「数据同步至」stale for plugin-only users. nil means no
// source has recorded a successful sync yet.
func (r *SyncStateReader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	queries := r.queriesFor(ctx)
	server, err := queries.GlobalLastSuccessAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: global sync watermark: %w", err)
	}
	plugin, err := queries.GlobalPluginLastSuccessAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: global plugin watermark: %w", err)
	}
	return latestInstant(sqlMaxInstant(server), sqlMaxInstant(plugin)), nil
}

// 绑定关系（bound）判定（《用户与登录》）：统一由领域纯函数 domain.EffectiveBound 决定。
// SERVER 渠道只认 platform_accounts；PLUGIN 渠道只认生效中的插件授权
// （status=ACTIVE、revoked_at IS NULL、expires_at > now）。插件渠道的历史账号行只是
// 「历史账号」展示，不再算 bound；统计/任务/概览共用同一条规则。

// ListBoundPlatforms returns the user's effectively bound platform codes in catalogue
// order (the OJD /statistics/platforms bound flag is decided here, never by "has data").
func (r *AccountRepo) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	accounts, err := r.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := r.queries(ctx).ListPluginAuthorizationsByUser(ctx, uuidValue(userID))
	if err != nil {
		return nil, fmt.Errorf("oji: list plugin authorizations for bound platforms: %w", err)
	}
	authorizations := make([]app.PluginAuthorization, 0, len(rows))
	for _, row := range rows {
		authorizations = append(authorizations, pluginFromRow(row))
	}
	return boundPlatforms(accounts, authorizations, r.clk.Now()), nil
}

// boundPlatforms is the pure bound relation projected over the platform catalogue.
func boundPlatforms(accounts []app.Account, authorizations []app.PluginAuthorization,
	now time.Time) []string {
	accountPlatforms := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		accountPlatforms[account.Platform] = true
	}
	authsByPlatform := make(map[string][]domain.PluginAuthorization, len(authorizations))
	for _, authorization := range authorizations {
		authsByPlatform[authorization.Platform] = append(authsByPlatform[authorization.Platform], authorization)
	}
	out := make([]string, 0, len(ojcatalog.All()))
	for _, spec := range ojcatalog.All() {
		if domain.EffectiveBound(spec.Channel, accountPlatforms[spec.Code], authsByPlatform[spec.Code], now) {
			out = append(out, spec.Code)
		}
	}
	return out
}
