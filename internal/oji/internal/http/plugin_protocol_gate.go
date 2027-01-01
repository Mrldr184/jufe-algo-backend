package http

// Plugin protocol gate (《数据从哪里来》, contract 426 UPGRADE_REQUIRED).
//
// SCOPE: only /api/plugin/*. The gate reads exactly one header and nothing else:
// no Cookie/session read, no DB access, no logging of the value. It therefore runs
// BEFORE session authentication and before any business code, and a stale userscript
// can never reach the database or the auth layer just by calling these endpoints.
//
// Status choice (deliberate, see the contract's 426 response):
//   - header absent            -> 426 UPGRADE_REQUIRED. Old scripts send no version at
//     all; the useful signal is "your client is too old, upgrade". A 400 would tell
//     them the request is malformed and invite a retry that can never succeed.
//   - header not an integer    -> 400 INVALID_ARGUMENT. The client is speaking the
//     protocol but broke the encoding; that is a client bug, not an upgrade problem,
//     and collapsing it into 426 would hide real script bugs during rollout.
//   - integer below minimum    -> 426 UPGRADE_REQUIRED (domain.ProtocolOK).
//
// Deliberately NOT applied to private /api/plugin-authorizations/* (browser session,
// current frontend) — only the userscript-facing /api/plugin/ prefix is versioned.

import (
	"net/http"
	"strconv"
	"strings"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// pluginProtocolPathPrefix is the only prefix the gate inspects.
const pluginProtocolPathPrefix = "/api/plugin/"

// pluginProtocolHeader is the version header every plugin request must carry.
const pluginProtocolHeader = "X-Plugin-Protocol-Version"

// PluginProtocolGate rejects stale/non-conforming plugin clients before auth. The
// composition root wraps the PUBLIC handler with it (path-scoped to /api/plugin/).
func PluginProtocolGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, pluginProtocolPathPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		raw := strings.TrimSpace(r.Header.Get(pluginProtocolHeader))
		if raw == "" {
			problem.Write(w, r, problem.FromError(app.ErrPluginProtocolTooOld))
			return
		}
		version, err := strconv.Atoi(raw)
		if err != nil {
			problem.Write(w, r, problem.FromError(
				problem.ErrInvalid(pluginProtocolHeader+" 必须是整数。")))
			return
		}
		if !domain.ProtocolOK(version) {
			problem.Write(w, r, problem.FromError(app.ErrPluginProtocolTooOld))
			return
		}
		next.ServeHTTP(w, r)
	})
}
