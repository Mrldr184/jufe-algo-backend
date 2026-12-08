package main

// serve subcommand: composition root, router wiring and graceful shutdown.
//
// Construction order (03 §1.7 / H §5): config -> slog -> pgxpool -> ADM
// (audit/config) -> River -> sessions/metrics -> router -> HTTP server.
// Shutdown order: HTTP Shutdown(<=10s) -> River.Stop(<=15s, hard stop on timeout)
// -> deferred pgxpool.Close.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/session"
)

// runServe assembles the composition root and blocks until SIGTERM/SIGINT.
func runServe() error {
	cfg, logger, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// W2: the tx-aware platform/db facade (Querier(ctx)/WithTx/AfterCommit) is
	// required by cross-domain units of work such as ORG claim registration.
	database, err := db.New(ctx, db.Config{
		URL:         cfg.DatabaseURL,
		MaxConns:    cfg.DBMaxConns,
		MinConns:    cfg.DBMinConns,
		LockTimeout: cfg.DBLockTimeout,
	}, logger)
	if err != nil {
		return err
	}
	defer database.Close()
	pool := database.Pool()

	if err := requireAdmin(ctx, pool); err != nil {
		return err
	}

	metricsRegistry, sessions, err := newMetricsAndSessions(ctx, cfg, logger, pool)
	if err != nil {
		return err
	}

	// Domains are built before the River client because OJI's sync-job use case is a
	// River worker (it must exist when the worker set is assembled).
	modules := newDomains(database, logger, sessions)

	riverClient, err := startRiverWithOJI(ctx, pool, logger, modules.ojiRun, modules.ojdata)
	if err != nil {
		return err
	}

	router := newRouter(ctx, cfg, database, logger, metricsRegistry, sessions, modules)
	server := newHTTPServer(cfg, router)
	logger.Info("serve: listening", "addr", cfg.HTTPAddr, "app_env", cfg.AppEnv, "version", version)

	httpErr := serveUntilSignal(ctx, server, logger)
	riverErr := stopRiver(riverClient, logger)
	if httpErr != nil {
		return httpErr
	}
	return riverErr
}

// startRiverWithOJI assembles the River client (OJI + OJD workers and periodic jobs),
// binds the enqueuer and starts the client. Kept out of runServe to stay inside the
// 60-line function budget (附录 I).
//
// Periodic jobs wired here (2026-12 现状):
//   - OJI: 过期清理 10min、到期扫描 1h、补投 1h、赛历 CF/AT 每小时第 20 分、力扣 6h 第 25 分；
//   - OJD: 榜单快照 60s（W3b-03）、成就 Signals 每小时（W3b-06）。
func startRiverWithOJI(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger,
	ojiRun *ojiRuntime, ojdataModule *ojdata.Module) (*river.Client[pgx.Tx], error) {
	ojiPeriodic, err := ojiPeriodicJobs()
	if err != nil {
		return nil, err
	}
	periodic := append(ojiPeriodic, ojdPeriodicJobs()...)
	client, err := newRiverClient(pool, logger, func(workers *river.Workers) {
		registerOJIWorkers(workers, ojiRun, logger)
		registerOJDWorkers(workers, ojdataModule)
	}, periodic)
	if err != nil {
		return nil, err
	}
	ojiRun.enqueuer.bind(client)
	if err := startRiver(ctx, client, logger); err != nil {
		return nil, err
	}
	return client, nil
}

// newRouter wires the composed router: public (IAM + OJI plugin) / merged private
// (IAM ORG OJD OJI TASK TEAM) / /healthz.
//
// Construction is split into three helpers so each function stays inside the
// complexity budget (附录 I §1: 单函数 ≤60 行).
func newRouter(ctx context.Context, cfg config.Config, database *db.DB, logger *slog.Logger,
	registry *metrics.Metrics, sessions *session.Manager, modules *domainModules) http.Handler {
	pool := database.Pool()
	limits := newRateLimits(trustForwardedFor(), logger)
	go limits.sweepLoop(ctx)
	health := httpapi.HealthHandler(httpapi.HealthDeps{
		Version:   version,
		DB:        dbHealthProbe(pool),
		Migration: migrationHealthProbe(pool),
		River:     riverHealthProbe(pool),
	})
	deps := newRouterDeps(
		// The protocol gate wraps the public handler (path-scoped to /api/plugin/), so a
		// stale userscript is rejected before auth/business and without touching the DB.
		limits.auth(pluginProtocolGate(newPublicHandler(publicHandlers{
			PublicHandler:         modules.iam.Public,
			PublicOJIEventHandler: modules.oji.PublicOJIEventHandler,
		}, logger))),
		limits.private(newPrivateTree(modules, logger)),
		health, sessions, modules.iam.Reader, logger, registry)
	return httpapi.NewRouterPlatform(deps)
}

// newRouterDeps assembles the router dependencies.
//
// Kept as its own function so a cmd/server test can exercise the REAL composition.
// The earlier session_version gap survived because the regression test rebuilt a
// middleware chain by hand: that copy had the check, the binary did not.
func newRouterDeps(public, private http.Handler, health http.HandlerFunc,
	sessions *session.Manager, versions session.VersionReader,
	logger *slog.Logger, registry *metrics.Metrics) httpapi.RouterDeps {
	return httpapi.RouterDeps{
		Public:   public,
		Private:  private,
		Health:   health,
		Sessions: sessions,
		// Required: every private request compares the session copy with the database
		// (08 §2.1-4). NewRouterPlatform refuses to build without it.
		Versions: versions,
		Logger:   logger,
		Metrics:  registry,
		Clock:    clock.System{},
	}
}

// newPrivateTree merges every domain private handler and wraps them with the
// forced-password-change gateway. A missing embed shows up as a 503 at request time,
// so TestHandlerWiringComplete and scripts/check-handler-wiring.py lock this list.
func newPrivateTree(modules *domainModules, logger *slog.Logger) http.Handler {
	merged := newPrivateHandler(privateHandlers{
		PrivateHandler:           modules.iam.Private,
		PrivateOrgHandler:        modules.org.Private,
		PrivateOJDHandler:        modules.ojdata.Private,
		AchievementOJDHandler:    modules.ojdata.Achievements,
		PrivateOJIBindingHandler: modules.oji.PrivateOJIBindingHandler,
		PrivateOJISyncJobHandler: modules.oji.PrivateOJISyncJobHandler,
		ClassStatsOJDHandler:     modules.ojdata.ClassStats,
		TeamStatsOJDHandler:      modules.ojdata.TeamStats,
		PrivateOJIEventHandler:   modules.oji.PrivateOJIEventHandler,
		PrivateTaskHandler:       modules.task.Private,
		PrivateTeamHandler:       modules.team.Private,
		PrivateOJIMatrixHandler:  modules.oji.PrivateOJIMatrixHandler,
	}, logger)
	return forcePasswordChange(merged, modules.iam.Private, logger)
}

// runMetrics runs the loopback-only metrics listener until shutdown.
func runMetrics(ctx context.Context, server *metrics.Server, logger *slog.Logger) {
	if err := server.Run(ctx); err != nil {
		logger.Error("metrics: server stopped", "error", err)
	}
}

// requireAdmin enforces "serve never creates accounts": startup fails fast with
// a seed hint when no ADMIN row exists (08 §2.3-2 / W2-08).
func requireAdmin(ctx context.Context, pool *pgxpool.Pool) error {
	hasAdmin, err := seed.HasAdmin(ctx, pool)
	if err != nil {
		return err
	}
	if !hasAdmin {
		return errors.New("no ADMIN account found: run `jufe-algo seed` (or the seed binary) " +
			"with BOOTSTRAP_ADMIN_PASSWORD before starting serve; serve never creates accounts")
	}
	return nil
}

// newHTTPServer builds the HTTP server around the assembled router.
func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// serveUntilSignal runs the server and performs the bounded HTTP shutdown on
// SIGTERM/SIGINT. River.Stop runs after this returns (see runServe).
func serveUntilSignal(ctx context.Context, server *http.Server, logger *slog.Logger) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("serve: shutdown signal received", "timeout", shutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	logger.Info("serve: http stopped")
	return nil
}

// newMetricsAndSessions starts the metrics server and builds the session manager.
// Extracted from runServe to stay inside the 60-line function budget (附录 I).
func newMetricsAndSessions(ctx context.Context, cfg config.Config, logger *slog.Logger,
	pool *pgxpool.Pool) (*metrics.Metrics, *session.Manager, error) {
	registry := metrics.New()
	server, err := metrics.NewServer(cfg.MetricsAddr, registry, logger)
	if err != nil {
		return nil, nil, err
	}
	go runMetrics(ctx, server, logger)
	sessions := session.NewManager(session.NewStore(pool), session.Options{
		CookieName: cfg.SessionCookieName,
		Secure:     cfg.AppEnv == "prod",
		Logger:     logger,
	})
	return registry, sessions, nil
}
