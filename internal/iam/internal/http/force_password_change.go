package http

// Forced password change gateway (no DDL).
//
// iam.users.password_changed_at IS NULL means the account still uses a password
// issued by seed or by an administrator. Such a session is locked down: every
// endpoint behind this gateway answers 403 FAILED_PRECONDITION so a shared
// temporary password can never be used to browse the platform.
//
// SCOPE (deliberate, do not "harden" it by adding a whitelist): this gateway wraps
// the PRIVATE mux only. The three things a locked account still needs — read the
// session, change the password, log out — live in the PUBLIC handler (/api/auth/*),
// which the gateway structurally never sees. A path whitelist here would therefore
// be unreachable dead code that falsely suggests auth routes are protected by this
// layer. If the auth routes are ever moved into the private mux, those exceptions
// must be reintroduced (and covered by a test) in the same change.

import (
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/problem"
)

// ForcePasswordChange wraps the private handler tree with the gateway. It must sit
// inside the platform router's private chain (after the principal is resolved) and
// outside every private domain handler.
func (h *PrivateHandler) ForcePasswordChange(next http.Handler, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mustChange, err := h.MustChangePassword(r.Context())
		if err != nil {
			logger.ErrorContext(r.Context(), "password-change gateway: check failed", "error", err)
			problem.Write(w, r, problem.FromError(problem.ErrUnavailable("会话校验暂不可用，请稍后重试。")))
			return
		}
		if mustChange {
			// Contract: HTTP 403 with code FAILED_PRECONDITION (the code's default status
			// is 409, so the status is overridden explicitly).
			blocked := problem.New(problem.FailedPrecondition,
				"首次登录或密码被重置后必须先修改密码。").WithStatus(http.StatusForbidden)
			problem.Write(w, r, problem.FromError(blocked))
			return
		}
		next.ServeHTTP(w, r)
	})
}
