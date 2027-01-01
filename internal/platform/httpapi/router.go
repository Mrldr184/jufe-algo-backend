package httpapi

import (
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/session"
)

// Router is the single top-level handler: one ServeMux with the public/private
// split from 《代码怎么组织》, the documented middleware order, and the problem+json
// guarantee for every error response (ProblemFallback).
//
// Composition root (cmd/server) constructs it explicitly; there is no init() and
// no package-level mutable state (《代码怎么组织》 #7, 《测试怎么做》).
type Router struct {
	handler http.Handler
}

// RouterDeps are the generated strict-server handlers plus the platform pieces.
type RouterDeps struct {
	// Public serves /api/auth/* and /api/plugin/* (browser session or plugin token).
	Public http.Handler
	// Private serves the rest of /api/* behind the private chain
	// Session -> CSRF -> session_version -> login gate (《代码怎么组织》; the gate and the
	// forced-password gateway are added by this router / the composition root).
	Private http.Handler
	// Health serves /healthz (outside /api, local-only).
	Health http.HandlerFunc
	// Sessions loads/saves the cookie session. Nil disables all session stages and
	// is only valid for routing-only test shims (no production caller does it).
	Sessions *session.Manager
	// Versions enforces session_version on every request carrying a session.
	Versions session.VersionReader
	// Principals loads the caller (role + display name) once per private request.
	Principals PrincipalSource
	Logger     *slog.Logger
	Metrics    MetricsRecorder
	// Clock is the injectable time source (nil means clock.System).
	Clock clock.Clock
}

// NewRouterPlatform assembles the middleware chain and mounts the route groups.
//
// It fails fast when a session manager exists without its two readers: the
// session_version reader is the mechanism that invalidates stale sessions after a
// password change, admin reset, disable or delete (《用户与登录》), and the principal
// source is what lets every private handler learn who is calling. Silently skipping
// either used to leave revocations ineffective (or every handler answering 401) with
// nothing failing, so a half-wired composition root now panics at startup instead
// of serving with a broken security promise.
func NewRouterPlatform(deps RouterDeps) *Router {
	validateSecurityDeps(deps)
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	mux := buildMux(deps, logger)
	root := withSession(deps, logger, ProblemFallback(logger)(mux))
	return &Router{handler: Chain(root, logger, deps.Metrics, deps.Clock)}
}

// ServeHTTP runs the documented middleware order then dispatches.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.handler.ServeHTTP(w, r) }

// buildMux mounts route groups; Go 1.22 patterns give exact method matching.
func buildMux(deps RouterDeps, logger *slog.Logger) *http.ServeMux {
	mux := http.NewServeMux()
	if deps.Public != nil {
		mux.Handle("/api/auth/", deps.Public)
		mux.Handle("/api/plugin/", deps.Public)
	}
	if deps.Private != nil {
		private := deps.Private
		// Default login gate for every private route (《权限与可见性》 + private.yaml root
		// security: every operation requires sessionCookie). Mounting it here — not
		// in each handler — makes "a new route forgot its session check" impossible.
		//
		// deps.Sessions == nil is a routing-only test shim (e.g. a bare private mux
		// in the fallback tests); the production composition root
		// (cmd/server.newRouterDeps) always passes a *session.Manager, so production
		// always gets the gate. RequireUser runs after LoadAndSave in withSession,
		// so the session is already loaded when it checks.
		if deps.Sessions != nil {
			private = ResolvePrincipal(deps.Sessions, deps.Principals, logger)(RequireUser(deps.Sessions)(private))
		}
		mux.Handle("/api/", private)
	}
	if deps.Health != nil {
		mux.HandleFunc("GET /healthz", deps.Health)
	}
	return mux
}

// validateSecurityDeps rejects compositions that would silently drop a security stage.
//
// Sessions without Versions means revocation is dead; Sessions without Principals
// means no handler could learn who is calling. Require all three or none (tests
// that exercise routing only pass none).
func validateSecurityDeps(deps RouterDeps) {
	if deps.Sessions == nil {
		return
	}
	if deps.Versions == nil {
		panic("httpapi: RouterDeps.Sessions set without RouterDeps.Versions; " +
			"session_version enforcement would be skipped (《用户与登录》). " +
			"Wire an implementation of session.VersionReader (cmd/server: iamModule.Reader).")
	}
	if deps.Principals == nil {
		panic("httpapi: RouterDeps.Sessions set without RouterDeps.Principals; " +
			"every private handler would answer 401 (《用户与登录》). " +
			"Wire an implementation of httpapi.PrincipalSource (cmd/server: iamModule.Reader).")
	}
}

// withSession adds Session -> Slide -> CSRF -> session_version.
//
// 《代码怎么组织》 fixes the private order as Session -> CSRF -> handler. The slide stage
// (idle refresh for ordinary sessions, ADR-030) and the session_version check are
// extra stages installed between them, so the nesting is
// LoadAndSave(SlideNonRemember(CSRF(RequireCurrentVersion(mux)))): a stale session
// that also lacks a CSRF token fails with CSRF_FAILED before the version lookup.
// Keep this comment in sync with the actual nesting (the old comment had version
// and CSRF swapped).
func withSession(deps RouterDeps, logger *slog.Logger, next http.Handler) http.Handler {
	if deps.Sessions == nil {
		return next
	}
	chain := next
	if deps.Versions != nil {
		chain = session.RequireCurrentVersion(deps.Sessions, deps.Versions, logger)(chain)
	}
	// Ordinary sessions keep the 30 minute idle window here: the manager-level window
	// is the longer remember-me one (ADR-030), so the short deadline has to be
	// re-applied on every request while the session is loaded.
	chain = session.SlideNonRemember(deps.Sessions)(chain)
	browserCSRF := CSRF(CSRFConfig{
		Sessions: deps.Sessions,
		Origin:   NewOriginProtection(),
		Exempt:   PluginExempt,
		Logger:   logger,
	})
	return deps.Sessions.LoadAndSave(browserCSRF(chain))
}

// topLevelMux builds the mux shared by both constructors. There is exactly ONE
// 404/405/500 rewriting implementation in this package (ProblemFallback); the mux
// is allowed to produce its native text/plain responses and they get rewritten.
func topLevelMux(mux *http.ServeMux, logger *slog.Logger, metrics MetricsRecorder, clk clock.Clock) http.Handler {
	return Chain(ProblemFallback(logger)(mux), logger, metrics, clk)
}
