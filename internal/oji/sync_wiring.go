package oji

import (
	"context"
	"log/slog"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/calendar"
	ojidomain "jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch/codeforces"
	"jufe-algo/internal/oji/internal/fetch/leetcode"
	"jufe-algo/internal/oji/internal/fetch/nowcoder"
	ojirepo "jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
)

// 服务端抓取与赛历抓取的组装。
//
// 为什么组装放在这里而不是 cmd/server：Go 的 internal 规则让 cmd/server（模块根的
// cmd/ 目录）无法 import internal/oji/internal/**，而仓储与平台 fetcher 都在那里。
// 本文件与 module.go 的 NewSyncJobService 同级，是 OJI 域对组合根暴露的装配点；
// cmd/server 只负责把 River 适配器（app.SyncEnqueuer）和 OJD 的 app 端口传入。

// ServerFetchers returns every platform fetcher the server can scrape (《用户与登录》:
// CF / NowCoder / LeetCode); AtCoder is browser-plugin synced like LUOGU/QOJ.
// Order is stable so tests can assert the set; the pipeline indexes it by platform
// code, so adding one here is the only wiring a new fetcher needs.
func ServerFetchers() []app.PlatformFetcher {
	return []app.PlatformFetcher{
		codeforces.New(),
		nowcoder.New(),
		leetcode.New(),
	}
}

// CalendarFetchers returns the three platform calendar fetchers (《数据从哪里来》).
func CalendarFetchers() []app.CalendarFetcher {
	return []app.CalendarFetcher{
		calendar.NewCodeforcesFetcher(nil, "", clock.System{}),
		calendar.NewAtCoderFetcher(nil, "", clock.System{}),
		calendar.NewLeetCodeFetcher(nil, ""),
	}
}

// NewServerSync builds the server-side fetch pipeline over the real repositories.
func NewServerSync(database *db.DB, ingest app.OJDIngest, enqueuer app.SyncEnqueuer,
	logger *slog.Logger) *app.ServerSync {
	states := ojirepo.NewSyncStateRepo(func(ctx context.Context) ojirepodb.DBTX {
		return database.Querier(ctx)
	})
	jobs := ojirepo.NewSyncJobRepo(database.Pool())
	return app.NewServerSync(app.ServerSyncDeps{
		States:   states,
		Jobs:     jobs,
		Queue:    states,
		Enqueuer: enqueuer,
		Ingest:   ingest,
		Fetchers: app.NewFetcherRegistry(ServerFetchers()...),
		// 上游新鲜度闸门（《数据从哪里来》）：停更时本轮记失败，不写 last_success_at。
		Sources: newSourceHealthService(database, logger),
		Tx:      database,
		Clock:   clock.System{},
		IDs:     ids.New(clock.System{}),
		Logger:  logger,
	})
}

// ServerSourceProbes returns the platforms whose upstream freshness the pipeline probes
// (《数据从哪里来》). Only a server-scraped platform exposing an anonymous site-wide
// window belongs here; AtCoder moved to plugin sync and the remaining server platforms
// expose no such window, so the set is empty. The gate stays platform-agnostic.
func ServerSourceProbes() []app.SourceProbe {
	return nil
}

// NewSourceHealthReader builds the read-only freshness view the ADMIN health snapshot
// serves. It never probes: the sync pipeline owns the upstream call, the health endpoint
// only reads the stored state (a slow mirror must not slow the admin page).
func NewSourceHealthReader(database *db.DB, logger *slog.Logger) *app.SourceHealthService {
	return newSourceHealthService(database, logger)
}

// newSourceHealthService assembles the freshness use case over the real repository.
func newSourceHealthService(database *db.DB, logger *slog.Logger) *app.SourceHealthService {
	store := ojirepo.NewSourceHealthRepo(func(ctx context.Context) ojirepodb.DBTX {
		return database.Querier(ctx)
	})
	return app.NewSourceHealthService(store, app.NewSourceProbeRegistry(ServerSourceProbes()...),
		clock.System{}, logger, ojidomain.DefaultSourceHealthConfig())
}

// NewCalendarSync builds the calendar sync over the three platform fetchers.
// sink is OJD's calendar upsert use case (ojdata/app.ContestService).
func NewCalendarSync(sink app.CalendarSink, logger *slog.Logger) *app.CalendarSync {
	return app.NewCalendarSync(CalendarFetchers(), sink, clock.System{}, logger)
}

// 数据源新鲜度对组合根暴露的读口（《数据从哪里来》）。
//
// cmd/server 与后台健康接口只读「存库状态」：探测由同步管线负责，接口路径上不打上游。
// 这里把域内类型换成组合根能看的扁平结构，避免 cmd/server 依赖 internal/oji/internal/**，
// 也让 httpapi 的响应类型只出现在组合根一处。

// SourceHealthService is the freshness use case (built by sync_wiring.go).
type SourceHealthService = app.SourceHealthService

// SourceHealthReading is one platform's stored upstream freshness.
type SourceHealthReading struct {
	Platform         string
	Status           string
	LastUpstreamAt   *time.Time
	CheckedAt        *time.Time
	ConsecutiveEmpty int
	LastError        *string
}

// SourceHealthReadings reads every wired platform's stored state (never probes).
func SourceHealthReadings(ctx context.Context, service *SourceHealthService) ([]SourceHealthReading, error) {
	if service == nil {
		return nil, nil
	}
	snapshots, err := service.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SourceHealthReading, 0, len(snapshots))
	for _, snapshot := range snapshots {
		out = append(out, SourceHealthReading{
			Platform:         snapshot.Platform,
			Status:           string(snapshot.Status),
			LastUpstreamAt:   snapshot.LastUpstreamAt,
			CheckedAt:        snapshot.CheckedAt,
			ConsecutiveEmpty: snapshot.ConsecutiveEmpty,
			LastError:        snapshot.LastError,
		})
	}
	return out, nil
}
