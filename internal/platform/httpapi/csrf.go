package httpapi

import (
	"log/slog"
	"net/http"
	"strings"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// CSRFHeaderName is the double-submit header fixed by ADR-001 / 00 §5.4.
const CSRFHeaderName = "X-CSRF-Token"

// PluginPathPrefix is the exact prefix exempted from cookie auth + CSRF.
const PluginPathPrefix = "/api/plugin/"

// safeMethods never mutate state; 00 §5.1 #1 also requires GET to be safe.
var safeMethods = map[string]struct{}{
	http.MethodGet:     {},
	http.MethodHead:    {},
	http.MethodOptions: {},
	http.MethodTrace:   {},
}

// CSRFConfig wires the two independent CSRF layers.
type CSRFConfig struct {
	// Sessions supplies the CSRF token stored in the server-side session.
	Sessions *session.Manager
	// Origin is net/http's cross-origin guard. It is defence in depth only:
	// per I-33 it does not validate any token and allows requests lacking
	// Origin/Sec-Fetch-Site, so it can never replace the double submit below.
	Origin *http.CrossOriginProtection
	// Exempt marks requests that carry their own credential instead of a cookie.
	Exempt func(*http.Request) bool
	Logger *slog.Logger
}

// CSRF enforces, in order: plugin exemption, cross-origin check, then the
// double-submit token for unsafe cookie-authenticated requests.
//
// Layer 1 (CrossOriginProtection) rejects obvious cross-site browser requests.
// Layer 2 (double submit) is the actual CSRF protection (I-33) and is mandatory.
func CSRF(config CSRFConfig) func(http.Handler) http.Handler {
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if config.Exempt != nil && config.Exempt(r) {
				next.ServeHTTP(w, r)
				return
			}
			if err := checkCrossOrigin(config.Origin, r); err != nil {
				logger.WarnContext(r.Context(), "cross-origin request rejected",
					"trace_id", problem.TraceID(r.Context()), "origin", r.Header.Get("Origin"))
				problem.Write(w, r, problem.FromError(problem.ErrCSRF("跨站请求已被拒绝。")))
				return
			}
			if !requiresToken(r) || !hasSession(config.Sessions, r) {
				next.ServeHTTP(w, r)
				return
			}
			if !validToken(config.Sessions, r) {
				problem.Write(w, r, problem.FromError(problem.ErrCSRF("缺少或无效的 X-CSRF-Token。")))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// checkCrossOrigin runs the net/http guard when configured.
func checkCrossOrigin(origin *http.CrossOriginProtection, r *http.Request) error {
	if origin == nil {
		return nil
	}
	return origin.Check(r)
}

// requiresToken reports whether the method must carry a CSRF token.
func requiresToken(r *http.Request) bool {
	_, safe := safeMethods[r.Method]
	return !safe
}

// hasSession reports whether a cookie session is present; anonymous unsafe
// requests (e.g. login, anonymous logout) have no session to protect.
func hasSession(manager *session.Manager, r *http.Request) bool {
	return manager != nil && manager.UserID(r.Context()) != ""
}

// validToken performs the constant-time double-submit comparison.
func validToken(manager *session.Manager, r *http.Request) bool {
	expected := manager.CSRFToken(r.Context())
	actual := strings.TrimSpace(r.Header.Get(CSRFHeaderName))
	return session.EqualToken(expected, actual)
}

// PluginExempt exempts exactly POST /api/plugin/* from cookie auth and CSRF.
//
// The credential on those endpoints is the body claim_code or the Header Token
// (08 §2.8 #5), so a Cookie/CSRF requirement would be both wrong and unusable.
// Method-scoped on purpose: a future GET/DELETE under the prefix must opt in.
func PluginExempt(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, PluginPathPrefix)
}

// NewOriginProtection builds the net/http cross-origin guard with a problem+json
// deny handler (the default writes plain text, which would break the contract).
func NewOriginProtection() *http.CrossOriginProtection {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		problem.Write(w, r, problem.FromError(problem.ErrCSRF("跨站请求已被拒绝。")))
	}))
	return protection
}
