package main

// serve subcommand: composition root, router wiring and graceful shutdown.
//
// Construction order (03 §1.7 / H §5): config -> slog -> pgxpool -> domain graph
// (IAM/ORG/OJD/OPS/CUL/CNT/EXP) -> River -> router -> HTTP server.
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

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	iamapp "jufe-algo/internal/iam/app"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/problem"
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

	// Enqueue adapters exist before the River client because the domains own the
	// workers it registers; startRiverWithDomains binds them right after NewClient.
	ojiEnqueuer := newOJISyncEnqueuer(logger)
	enqueuers := newW5Enqueuers()
	domains, err := newDomains(cfg, database, logger, sessions, enqueuers)
	if err != nil {
		return err
	}
	domains.OJI = newOJIBindingModule(database, logger, sessions,
		domains.IAM, domains.OJD.Purger, ojiEnqueuer)

	// The export HTTP handler owns its own store; this root instance only drives the
	// hourly expiry sweep (the store is stateless over the shared pool).
	idempotency := httpapi.NewIdempotencyStore(pool, clock.System{})
	riverClient, err := startRiverWithDomains(ctx, pool, logger, domains,
		ojiEnqueuer, enqueuers, idempotency)
	if err != nil {
		return err
	}

	router := newRouter(ctx, cfg, database, logger, metricsRegistry, sessions, domains)
	server := newHTTPServer(cfg, router)
	logger.Info("serve: listening", "addr", cfg.HTTPAddr, "app_env", cfg.AppEnv, "version", version)

	httpErr := serveUntilSignal(ctx, server, logger)
	riverErr := stopRiver(riverClient, logger)
	if httpErr != nil {
		return httpErr
	}
	return riverErr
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

// newRouter wires the composed router: IAM public + merged private + /healthz.
//
// Construction is split into three helpers so each function stays inside the
// complexity budget (附录 I §1: 单函数 ≤60 行).
func newRouter(ctx context.Context, cfg config.Config, database *db.DB, logger *slog.Logger,
	registry *metrics.Metrics, sessions *session.Manager, domains *domainSet) http.Handler {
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
			PublicHandler:             domains.IAM.Public,
			PublicOJIEventHandler:     domains.OJI.PublicOJIEventHandler,
			unimplementedPublicPlugin: newUnimplementedPublicPlugin(),
		}, logger))),
		limits.private(newPrivateTree(domains, logger)),
		health, sessions, domains.IAM.Reader, logger, registry)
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

// ojdataPrincipalResolver maps the session user onto an OJD principal (role from
// the IAM reader; OJD never reads iam.users directly, ADR-019).
func ojdataPrincipalResolver(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (ojdataapp.Principal, error) {
	return func(ctx context.Context) (ojdataapp.Principal, error) {
		userID := sessions.UserID(ctx)
		if userID == "" {
			return ojdataapp.Principal{}, problem.ErrUnauthenticated("请先登录。")
		}
		users, err := reader.GetUsersByIDs(ctx, []string{userID})
		if err != nil {
			return ojdataapp.Principal{}, err
		}
		role := "STUDENT"
		if len(users) > 0 {
			role = users[0].Role
		}
		return ojdataapp.Principal{UserID: userID, Role: role}, nil
	}
}

// newPrivateTree merges every domain's private handler and wraps the result with
// the forced-password-change gateway.
func newPrivateTree(domains *domainSet, logger *slog.Logger) http.Handler {
	merged := newPrivateHandler(privateHandlers{
		PrivateHandler:           domains.IAM.Private,
		PrivateOrgHandler:        domains.Org.Private,
		PrivateOJDHandler:        domains.OJD.Private,
		AchievementOJDHandler:    domains.OJD.Achievements,
		PrivateOJIBindingHandler: domains.OJI.PrivateOJIBindingHandler,
		PrivateOJISyncJobHandler: domains.OJI.PrivateOJISyncJobHandler,
		ClassStatsOJDHandler:     domains.OJD.ClassStats,
		TeamStatsOJDHandler:      domains.OJD.TeamStats,
		PrivateOJIEventHandler:   domains.OJI.PrivateOJIEventHandler,
		PrivateCultureHandler:    domains.Culture.Private,
		contentPrivateHandler:    domains.Content.Private,
		PrivateExportHandler:     domains.Export.Private,
		PrivateADMHandler:        domains.ADM.Private,
	}, logger)
	return forcePasswordChange(merged, domains.IAM.Private, logger)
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
