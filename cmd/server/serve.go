package main

// serve subcommand: composition root, router wiring and graceful shutdown.
//
// Construction order (《代码怎么组织》 / 《本地跑起来》): config -> slog -> pgxpool -> domain graph
// (IAM/ORG/TEAM/OJD/OJI/TASK/ADM, then the W5 CUL/CNT/EXP attach) -> River ->
// router -> HTTP server.
// Shutdown order: HTTP Shutdown(<=10s) -> River.Stop(<=15s, hard stop on timeout)
// -> cancel the River parent ctx -> deferred pgxpool.Close.
//
// River MUST NOT inherit the signal ctx (W7-R46): canceling it at SIGTERM aborts the
// maintenance services' in-flight transactions ("maintenance.PeriodicJobEnqueuer:
// Error starting transaction error=context canceled" — PeriodicJobEnqueuer's
// staggered start is a CancellableSleep, so an early signal goes straight into its
// first INSERT with a dead ctx) and leaves no room for SoftStopTimeout to work.
// River therefore gets its own ctx, canceled only after Stop returns (《代码怎么组织》).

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

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/oji"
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
	ctx, stop, riverCtx, cancelRiver := serveContexts()
	defer stop()
	// Covers every early return (config/db/admin failures) as well as the happy path:
	// the River ctx is canceled before the deferred pool.Close runs (defers are LIFO).
	defer cancelRiver()

	database, err := openServeDatabase(ctx, cfg, logger)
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
	startMetricsSampler(ctx, pool, metricsRegistry, logger)

	// Domains are built before the River client because OJI's sync-job use case is a
	// River worker (it must exist when the worker set is assembled). The W5 domains are
	// attached next: CUL/CNT/EXP need config plus IAM's late-bound deletion hooks.
	modules := newDomains(database, logger, sessions)
	if err := attachW5Domains(cfg, database, logger, modules); err != nil {
		return err
	}
	startCultureAssetGC(ctx, cfg, modules)

	// The export HTTP handler owns its own store; this root instance only drives the
	// hourly expiry sweep (the store is stateless over the shared pool).
	idempotency := httpapi.NewIdempotencyStore(pool, clock.System{})
	riverClient, err := startRiverWithDomains(riverCtx, pool, logger, metricsRegistry, modules, idempotency, cfg.OJIStartupFetch)
	if err != nil {
		return err
	}

	router := newRouter(ctx, cfg, database, logger, metricsRegistry, sessions, modules)
	server := newHTTPServer(cfg, router)
	logger.Info("serve: listening", "addr", cfg.HTTPAddr, "app_env", cfg.AppEnv, "version", version)

	httpErr := serveUntilSignal(ctx, server, logger)
	riverErr := stopRiver(riverClient, logger)
	// Only now: the soft stop (15s) is what lets in-flight jobs finish; canceling the
	// parent ctx first would kill them and turn River.Stop into a no-op deadline race.
	cancelRiver()
	if httpErr != nil {
		return httpErr
	}
	return riverErr
}

// serveContexts wires the two contexts the process needs at shutdown:
//
//   - ctx: the signal ctx (SIGTERM/SIGINT). HTTP shutdown, the metrics listener and
//     the rate-limit sweeper follow it — they must stop the moment the signal lands.
//   - riverCtx: an independent child of context.Background(). River's maintenance
//     services and workers keep it until River.Stop returns, so an in-flight periodic
//     INSERT / job is never canceled mid-transaction (W7-R46) and SoftStopTimeout
//     really applies. cancelRiver is called after stopRiver (runServe), never before.
func serveContexts() (ctx context.Context, stop func(), riverCtx context.Context, cancelRiver func()) {
	ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	riverCtx, cancelRiver = context.WithCancel(context.Background())
	return ctx, stop, riverCtx, cancelRiver
}

// openServeDatabase opens the tx-aware platform/db facade and fails fast on a dead
// database. Extracted from runServe to stay inside the 60-line function budget.
func openServeDatabase(ctx context.Context, cfg config.Config, logger *slog.Logger) (*db.DB, error) {
	database, err := db.New(ctx, db.Config{
		URL:         cfg.DatabaseURL,
		MaxConns:    cfg.DBMaxConns,
		MinConns:    cfg.DBMinConns,
		LockTimeout: cfg.DBLockTimeout,
	}, logger)
	if err != nil {
		return nil, err
	}
	return database, nil
}

// startCultureAssetGC launches the orphan culture-image sweep (《文化与公告》): one
// background loop owned by this root, same shape as session.RunCleanup. The signal ctx
// stops it at shutdown; with the feature disabled nothing is started (the module still
// serves the API either way).
func startCultureAssetGC(ctx context.Context, cfg config.Config, modules *domainModules) {
	if !cfg.CultureAssetGC.Enabled {
		return
	}
	go modules.culture.AssetGC.Run(ctx)
}

// newRouter wires the composed router: public (IAM + OJI plugin) / merged private
// (IAM ORG OJD OJI TASK TEAM + CUL CNT EXP ADM-OPS) / /healthz.
//
// Construction is split into three helpers so each function stays inside the
// complexity budget (《测试怎么做》: 单函数 ≤60 行).
func newRouter(ctx context.Context, cfg config.Config, database *db.DB, logger *slog.Logger,
	registry *metrics.Metrics, sessions *session.Manager, modules *domainModules) http.Handler {
	pool := database.Pool()
	health := httpapi.HealthHandler(healthDeps(pool))
	// IAM's reader is both the session_version reader and the principal source: the
	// account row is the single truth for "is this session still valid" and "who is
	// calling" (《用户与登录》).
	reader := modules.iam.Reader
	deps := newRouterDeps(
		// The protocol gate wraps the public handler (path-scoped to /api/plugin/), so a
		// stale userscript is rejected before auth/business and without touching the DB.
		oji.PluginProtocolGate(newPublicHandler(publicHandlers{
			PublicHandler:         modules.iam.Public,
			PublicOJIEventHandler: modules.oji.PublicOJIEventHandler,
		}, logger)),
		newPrivateTree(modules, logger),
		health, sessions, reader, reader, logger, registry)
	return httpapi.NewRouterPlatform(deps)
}

// newRouterDeps assembles the router dependencies.
//
// Kept as its own function so a cmd/server test can exercise the REAL composition.
// The earlier session_version gap survived because the regression test rebuilt a
// middleware chain by hand: that copy had the check, the binary did not.
func newRouterDeps(public, private http.Handler, health http.HandlerFunc,
	sessions *session.Manager, versions session.VersionReader, principals httpapi.PrincipalSource,
	logger *slog.Logger, registry *metrics.Metrics) httpapi.RouterDeps {
	return httpapi.RouterDeps{
		Public:   public,
		Private:  private,
		Health:   health,
		Sessions: sessions,
		// Required: every private request compares the session copy with the database
		// (《用户与登录》). NewRouterPlatform refuses to build without it.
		Versions: versions,
		// Required: every private handler learns who is calling from the principal the
		// router resolves once per request. IAM's reader is the single source.
		Principals: principals,
		Logger:     logger,
		Metrics:    registry,
		Clock:      clock.System{},
	}
}

// newPrivateTree merges every domain private handler and wraps them with the
// IAM-owned guards: the forced-password-change gateway around the merged tree, the
// strict PATCH /api/users guard inside it. A missing embed shows up as a 503 at
// request time, so TestHandlerWiringComplete and scripts/check-handler-wiring.py lock
// this list.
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
		PrivateCultureHandler:    modules.culture.Private,
		contentPrivateHandler:    modules.content.Private,
		PrivateExportHandler:     modules.export.Private,
		PrivateADMHandler:        modules.adm.Private,
	}, logger)
	return modules.iam.Private.ForcePasswordChange(modules.iam.Private.StrictUserPatch(merged), logger)
}

// runMetrics runs the loopback-only metrics listener until shutdown.
func runMetrics(ctx context.Context, server *metrics.Server, logger *slog.Logger) {
	if err := server.Run(ctx); err != nil {
		logger.Error("metrics: server stopped", "error", err)
	}
}

// requireAdmin enforces "serve never creates accounts": startup fails fast with
// a seed hint when no ADMIN row exists (《用户与登录》 / W2-08).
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
// Extracted from runServe to stay inside the 60-line function budget (《测试怎么做》).
func newMetricsAndSessions(ctx context.Context, cfg config.Config, logger *slog.Logger,
	pool *pgxpool.Pool) (*metrics.Metrics, *session.Manager, error) {
	registry := metrics.New()
	server, err := metrics.NewServer(cfg.MetricsAddr, registry, logger)
	if err != nil {
		return nil, nil, err
	}
	go runMetrics(ctx, server, logger)
	store := session.NewStore(pool)
	sessions := session.NewManager(store, session.Options{
		CookieName: cfg.SessionCookieName,
		Secure:     cfg.AppEnv == "prod",
		Clock:      clock.System{},
		Logger:     logger,
	})
	// Expired session rows have no other sweeper: Find fails closed (expiry > now()),
	// but dead rows would accumulate forever, and remember-me sessions live for weeks
	// (ADR-030). The loop follows the signal ctx so shutdown stops it with the server.
	go session.RunCleanup(ctx, store, session.CleanupInterval, logger)
	return registry, sessions, nil
}
