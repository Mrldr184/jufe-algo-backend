// Package ojdata is the OJD domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases) / internal/{domain,repo,http}. The
// composition root injects collaborators explicitly; no init(), no globals.
package ojdata

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	privateapi "jufe-algo/api/gen/go/private"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/achievement"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/ojdata/worker"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	Pool       *pgxpool.Pool
	Clock      clock.Clock
	IDs        *ids.Generator
	Tx         tx.Runner
	SignalSink app.SignalSink
	Logger     *slog.Logger
	// ClassMembers is ORG's app Reader adapter (class brief + member ids).
	ClassMembers app.ClassMemberSource
	// Teams is TEAM's app Reader adapter: team statistics resolve the team header
	// through TEAM's read port instead of reading team.teams directly.
	Teams app.TeamLookup
	// UserReader and OrgReader are IAM/ORG's app Readers. The contest matrix fills
	// display fields through them instead of joining iam/org in SQL (ADR-019).
	UserReader iamapp.UserDirectory
	OrgReader  app.OrgReader
	// BoundPlatforms is OJI's binding read port: /statistics/platforms decides
	// bound from the binding relation, and OJD must never read oj.platform_accounts
	// itself (ADR-019). The composition root late-binds it because OJD is built
	// before OJI (OJI depends on OJD's ingest/purger ports).
	BoundPlatforms app.BoundPlatformSource
}

// Module exposes the OJD HTTP handler and the read ports other domains use.
type Module struct {
	Handler *ojdatahttp.Handler
	Private *PrivateOJDHandler
	// Achievements is the GET /api/achievements handler (distinct type name so the
	// composition root can embed it next to the other domain handlers).
	Achievements  *AchievementOJDHandler
	RankingWorker *worker.RankingWorker
	SignalsWorker *worker.SignalsWorker
	Signals       *app.SignalsService
	// ContestBackfill materializes contests/participations from the calendar and
	// stored submissions (《数据从哪里来》「参赛记录来源」); the worker runs it hourly.
	ContestBackfill       *app.ContestBackfillService
	ContestBackfillWorker *worker.ContestBackfillWorker
	Submissions           *app.SubmissionService
	Statistics            *app.StatisticsService
	Ingest                *app.IngestService
	Resolve               *app.ResolveService
	Rankings              *app.RankingService
	Contests              *app.ContestService
	// ContestWriter is the narrow write port OJI/workers use to upsert contests
	// and participation rows (《数据从哪里来》). It is not an HTTP surface.
	ContestWriter app.ContestWriter
	// ContestAggregates is the narrow read port OJI uses for GET
	// /api/contests/{id}/matrix (《代码怎么组织》).
	ContestAggregates *app.ContestAggregateService
	// Purger is the narrow same-transaction port OJI uses on unbind/rebind
	// (《用户与登录》). It is the repo implementation, not an HTTP surface.
	Purger app.PlatformDataPurger
	// SubmissionCounts is OJI's cross-domain read port for current per-platform
	// submission counts (overview confirmation numbers, 《用户与登录》).
	SubmissionCounts *app.SubmissionCountService
	// TeamStats is GET /api/teams/{id}/statistics.
	TeamStats *TeamStatsOJDHandler
	// ClassStats is GET /api/classes/{id}/statistics.
	ClassStats *ClassStatsOJDHandler
	// ClassMembers adapts ORG's app Reader for OJD class statistics.
	ClassMembers app.ClassMemberSource
	// Export is the EXP read model: keyset pages of real submissions plus the
	// row-count precheck (《导出》). Only the EXP domain calls it.
	Export *app.ExportService
	// AchievementSink is the achievement writer the Signals job publishes to
	// (app.SignalSink). The composition root asserts it is wired; New also defaults
	// Deps.SignalSink to it so the read-model job can never be a silent dry run.
	AchievementSink app.SignalSink
	// TaskJudge is the narrow batch read port TASK's judging engine consumes
	// (《任务》). It is the repo implementation, not an HTTP surface.
	TaskJudge app.TaskJudgeSource
	// UserPurger removes all OJD rows on account deletion (《用户与登录》).
	// It is distinct from Purger (OJI unbind) and satisfies iam.app.Purger.
	UserPurger app.UserDataPurger
	// Report is OJD's read-only period-report source port.
	Report *app.ReportService
}

// New builds the module: repo -> use cases -> http adapter.
func New(deps Deps) *Module {
	store := repo.New(deps.Pool)
	submissions := app.NewSubmissionService(store)
	statistics := app.NewStatisticsService(store, deps.Clock, deps.BoundPlatforms)
	ingest := app.NewIngestService(store, deps.Tx, deps.Clock, deps.IDs)
	resolve := app.NewResolveService()
	rankings := app.NewRankingService(store, deps.Tx, deps.IDs, deps.Clock, deps.Logger)
	contests := app.NewContestService(store, store, deps.Clock)
	contestWriter := app.NewContestWriteService(store, deps.Tx, deps.Clock)
	contestAggregates := app.NewContestAggregateService(store, deps.UserReader, deps.OrgReader)
	achievements := achievement.NewService(repo.NewAchievementStore(deps.Pool, deps.Clock.Now), deps.Clock.Now)
	// Signals 作业的产出就是 ojdata.achievement_unlocks：sink 缺省指向 OJD 自己
	// 的成就写入实现，避免组合根漏注入时作业静默变成 dry-run（历史缺陷：成就永远不落库）。
	signalSink := deps.SignalSink
	if signalSink == nil {
		signalSink = achievements
	}
	signals := app.NewSignalsService(store, deps.Clock, signalSink, deps.Logger)
	// 未解锁成就没有落库位置（《数据长什么样》），GET /api/achievements 的进度只能读时现算。
	achievementProgress := app.NewAchievementProgressService(store, deps.Clock)
	contestBackfill := app.NewContestBackfillService(store, deps.Tx, deps.Clock)
	teamStats := app.NewTeamStatsService(deps.Teams, store, deps.Clock)
	classStats := app.NewClassStatisticsService(deps.ClassMembers, store, store, store, deps.Clock)
	handler := ojdatahttp.New(submissions, statistics, rankings, contests, resolve, deps.Clock)
	return &Module{Handler: handler, Purger: store, TeamStats: &TeamStatsOJDHandler{inner: ojdatahttp.NewTeamStatsHandler(teamStats)},
		ClassStats:   &ClassStatsOJDHandler{inner: ojdatahttp.NewClassStatsHandler(classStats)},
		ClassMembers: deps.ClassMembers, Achievements: &AchievementOJDHandler{inner: ojdatahttp.NewAchievementHandler(achievements, achievementProgress, deps.Logger)},
		Export:          app.NewExportService(store),
		Private:         newPrivateOJDHandler(handler),
		RankingWorker:   worker.NewRankingWorker(rankings, deps.Logger),
		SignalsWorker:   worker.NewSignalsWorker(signals, deps.Logger),
		Signals:         signals,
		ContestBackfill: contestBackfill, ContestBackfillWorker: worker.NewContestBackfillWorker(contestBackfill, deps.Logger),
		Submissions: submissions, Statistics: statistics, Ingest: ingest, Resolve: resolve,
		Rankings: rankings, Contests: contests, ContestWriter: contestWriter,
		ContestAggregates: contestAggregates, AchievementSink: achievements,
		TaskJudge: store, UserPurger: store, Report: app.NewReportService(repo.NewReportRepo(deps.Pool)),
		SubmissionCounts: app.NewSubmissionCountService(store)}
}

// WaitForReady is a compile-time artifact so ctx stays imported; it can go once
// this file needs context.Context for a real constructor.
var _ = context.Background

// AchievementOJDHandler re-exports the achievement operation for cmd/server.
//
// Separate type name (not PrivateHandler) so the composition root can embed it
// beside the other OJD handler without an embedded-field collision.

// AchievementOJDHandler implements GET /api/achievements.
type AchievementOJDHandler struct {
	inner *ojdatahttp.AchievementHandler
}

// GetAchievements implements the contract operation.
func (h *AchievementOJDHandler) GetAchievements(ctx context.Context, request privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return h.inner.GetAchievements(ctx, request)
}

// ClassStatsOJDHandler re-exports the class statistics operation for cmd/server.

// ClassStatsOJDHandler implements GET /api/classes/{id}/statistics.
type ClassStatsOJDHandler struct {
	inner *ojdatahttp.ClassStatsHandler
}

// GetClassStatistics implements the contract operation.
func (h *ClassStatsOJDHandler) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return h.inner.GetClassStatistics(ctx, request)
}

// TeamStatsOJDHandler re-exports the team statistics operation for cmd/server.

// TeamStatsOJDHandler implements GET /api/teams/{id}/statistics.
type TeamStatsOJDHandler struct {
	inner *ojdatahttp.TeamStatsHandler
}

// GetTeamStatistics implements the contract operation.
func (h *TeamStatsOJDHandler) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return h.inner.GetTeamStatistics(ctx, request)
}
