package main

// Forced password change gateway (W2-03 semantics, no DDL).
//
// iam.users.password_changed_at IS NULL means the account still uses a password
// issued by seed or by an administrator. Such a session may only read the session,
// change the password, or log out; every other private endpoint answers
// 403 FAILED_PRECONDITION so a shared temporary password can never be used to
// browse the platform.

import (
	"context"
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/problem"
)

// passwordChangeChecker reports whether the current session must change its password.
type passwordChangeChecker interface {
	MustChangePassword(ctx context.Context) (bool, error)
}

// allowedWhilePasswordChange is matched by EXACT method + path (never by prefix):
// a prefix match would blanket-allow every /api/auth/* route.
var allowedWhilePasswordChange = map[string]struct{}{
	http.MethodGet + " /api/auth/session":    {},
	http.MethodDelete + " /api/auth/session": {},
	http.MethodPatch + " /api/auth/password": {},
}

// forcePasswordChange wraps the private handler with the gateway.
func forcePasswordChange(next http.Handler, checker passwordChangeChecker, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, allowed := allowedWhilePasswordChange[r.Method+" "+r.URL.Path]; allowed {
			next.ServeHTTP(w, r)
			return
		}
		mustChange, err := checker.MustChangePassword(r.Context())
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
