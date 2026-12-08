package oji

// 服务端抓取与赛历抓取的组装（W3c-08/09/10）。
//
// 为什么组装放在这里而不是 cmd/server：Go 的 internal 规则让 cmd/server（模块根的
// cmd/ 目录）无法 import internal/oji/internal/**，而仓储与平台 fetcher 都在那里。
// 本文件与 module.go 的 NewSyncJobService 同级，是 OJI 域对组合根暴露的装配点；
// cmd/server 只负责把 River 适配器（app.SyncEnqueuer）和 OJD 的 app 端口传入。

import (
	"context"
	"log/slog"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/calendar"
	"jufe-algo/internal/oji/internal/fetch/atcoder"
	"jufe-algo/internal/oji/internal/fetch/codeforces"
	ojirepo "jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
)

// ServerFetchers returns the platform fetchers the server can scrape today.
//
// NowCoder (W3c-06) and LeetCode (W3c-07) register here when their fetchers land;
// until then the pipeline records FETCHER_UNAVAILABLE on their jobs instead of
// silently skipping the platform (see app.ServerSync).
func ServerFetchers() []app.PlatformFetcher {
	return []app.PlatformFetcher{codeforces.New(), atcoder.New()}
}

// CalendarFetchers returns the three platform calendar fetchers (08 §2.16-2).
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
		Tx:       database,
		Clock:    clock.System{},
		IDs:      ids.New(clock.System{}),
		Logger:   logger,
	})
}

// NewCalendarSync builds the calendar sync over the three platform fetchers.
// sink is OJD's calendar upsert use case (ojdata/app.ContestService).
func NewCalendarSync(sink app.CalendarSink, logger *slog.Logger) *app.CalendarSync {
	return app.NewCalendarSync(CalendarFetchers(), sink, clock.System{}, logger)
}
