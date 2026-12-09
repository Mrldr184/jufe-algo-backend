package main

// Request rate limits (08 §2.1-5). Numbers come from the spec, not from tuning:
//   login                 5/min per IP+account, burst 5
//   claim / teacher reg   5/min per IP,          burst 5
//   plugin claim/token    5/min per IP,          burst 15   (W7-R21)
//   normal private API   30/s  per IP,           burst 60
// Export limits (10/h per user + 1 in flight) belong to W5/W6 and are NOT here.
//
// The plugin bucket is the application-layer half of 08 §2.1-5 / I-132
// (「插件 claim/token 5r/m（IP，burst 15），应用层，另受 Nginx 30r/s 叠加」).
// The edge limit is a second layer, never the only defense: claim_code / verifier
// are high-entropy so brute force is not the risk — a single IP hammering these two
// UPDATE paths (或边缘配置漂移后裸奔) is.
//
// Client IP policy (must stay explicit, never guess):
//   - default: the connection peer (RemoteAddr). X-Forwarded-For is IGNORED,
//     because any client can send that header and forge its identity;
//   - opt-in: TRUST_FORWARDED_FOR=true means a reverse proxy in front of us
//     OVERWRITES X-Forwarded-For with the real peer, and only then the LEFTMOST
//     value is used.
//
// The proxy MUST overwrite, never append. The required nginx line is:
//
//	proxy_set_header X-Forwarded-For $remote_addr;
//
// `$proxy_add_x_forwarded_for` is FORBIDDEN here: it appends, so a client-sent
// header stays leftmost and this code would key the token bucket on an attacker-
// chosen value — every forged value becomes a fresh bucket, which defeats both the
// 5/min login limit and its "failures count too" enumeration resistance. The deploy
// templates enforce the overwrite (deploy/scripts/check-nginx.sh asserts it and
// preflight.sh fails if the template regresses); see deploy/ENV.md §1.
//
// If a CDN/SLB is ever added in front: do NOT trust the raw header. Enable
// ngx_http_realip_module in nginx (`set_real_ip_from <trusted CIDR>` plus
// `real_ip_header X-Forwarded-For`) so `$remote_addr` becomes the real client, and
// keep the overwrite semantics above.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/ratelimit"
)

const (
	// loginPerMinute is 08 §2.1-5 (5r/m, burst 5), keyed by IP+username.
	loginPerMinute = 5
	loginBurst     = 5
	// registrationPerMinute covers claim and teacher registration (5r/m per IP).
	registrationPerMinute = 5
	registrationBurst     = 5
	// pluginPerMinute covers the browser-extension claim/token exchange (5r/m per IP,
	// burst 15) — 08 §2.1-5 / I-132, W7-R21.
	pluginPerMinute = 5
	pluginBurst     = 15
	// apiPerSecond is the普通 API 30r/s per IP with burst 60.
	apiPerSecond = 30
	apiBurst     = 60

	// loginPeekLimit bounds how much of a login body the middleware buffers.
	loginPeekLimit          = 8 << 10
	rejectRetryAfterSeconds = 60

	loginPath          = "/api/auth/session"
	claimPath          = "/api/auth/claim-registrations"
	teacherPath        = "/api/auth/teacher-registrations"
	pluginClaimPath    = "/api/plugin/claims"
	pluginTokenPath    = "/api/plugin/tokens"
	forwardedForHeader = "X-Forwarded-For"
)

// rateLimits holds the four spec-mandated buckets.
type rateLimits struct {
	login        *ratelimit.Limiter
	registration *ratelimit.Limiter
	plugin       *ratelimit.Limiter
	api          *ratelimit.Limiter
	trustProxy   bool
	logger       *slog.Logger
}

// newRateLimits builds the buckets; trustProxy is opt-in (see the file header).
func newRateLimits(trustProxy bool, logger *slog.Logger) *rateLimits {
	if logger == nil {
		logger = slog.Default()
	}
	return &rateLimits{
		login: ratelimit.New(ratelimit.Config{
			Limit: rate.Every(time.Minute / loginPerMinute), Burst: loginBurst}),
		registration: ratelimit.New(ratelimit.Config{
			Limit: rate.Every(time.Minute / registrationPerMinute), Burst: registrationBurst}),
		plugin: ratelimit.New(ratelimit.Config{
			Limit: rate.Every(time.Minute / pluginPerMinute), Burst: pluginBurst}),
		api:        ratelimit.New(ratelimit.Config{Limit: rate.Limit(apiPerSecond), Burst: apiBurst}),
		trustProxy: trustProxy,
		logger:     logger,
	}
}

// trustForwardedFor reads the opt-in switch once at startup.
func trustForwardedFor() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("TRUST_FORWARDED_FOR")), "true")
}

// auth wraps the public handler: login, both registrations and the two plugin
// credential endpoints are limited; every other public path passes through untouched.
// Wrapping order matters for auth semantics: the plugin protocol gate lives INSIDE
// this middleware (serve.go), so a stale/wrong version still consumes a token.
func (l *rateLimits) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == loginPath:
			if !l.allowLogin(w, r) {
				return
			}
		case r.Method == http.MethodPost && (r.URL.Path == claimPath || r.URL.Path == teacherPath):
			// Registrations count on IP only (08 §2.1-5) and count failures too.
			if !l.registration.Allow(l.clientIP(r)) {
				l.reject(w, r, "注册请求过于频繁，请稍后再试。")
				return
			}
		case r.Method == http.MethodPost && (r.URL.Path == pluginClaimPath || r.URL.Path == pluginTokenPath):
			// Plugin claim/token counts on IP only, failures included (08 §2.1-5 / I-132).
			if !l.plugin.Allow(l.clientIP(r)) {
				l.reject(w, r, "插件请求过于频繁，请稍后再试。")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// private wraps the private tree with the 30r/s per-IP bucket.
func (l *rateLimits) private(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.api.Allow(l.clientIP(r)) {
			w.Header().Set("Retry-After", "1")
			problem.Write(w, r, problem.FromError(problem.ErrRateLimited("请求过于频繁，请稍后再试。")))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowLogin consumes one token for IP+username, independent of the outcome.
//
// It runs before authentication, so a wrong password ALSO burns a token: that is
// what makes the limit enumeration-resistant (08 §2.1-5: 失败不区分原因).
func (l *rateLimits) allowLogin(w http.ResponseWriter, r *http.Request) bool {
	username := peekUsername(r)
	if l.login.Allow(l.clientIP(r) + "\x00" + strings.ToLower(username)) {
		return true
	}
	l.reject(w, r, "登录尝试过于频繁，请稍后再试。")
	return false
}

// cheatSheet
// peekUsername reads (and restores) up to loginPeekLimit of the JSON body.
func peekUsername(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, loginPeekLimit))
	if err != nil {
		return ""
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	var payload struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return payload.Username
}

// clientIP resolves the caller key under the documented trust policy.
func (l *rateLimits) clientIP(r *http.Request) string {
	if l.trustProxy {
		if forwarded := r.Header.Get(forwardedForHeader); forwarded != "" {
			if leftmost := strings.TrimSpace(strings.Split(forwarded, ",")[0]); leftmost != "" {
				return leftmost
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// reject writes the 429 problem response with Retry-After.
func (l *rateLimits) reject(w http.ResponseWriter, r *http.Request, detail string) {
	w.Header().Set("Retry-After", strconv.Itoa(rejectRetryAfterSeconds))
	problem.Write(w, r, problem.FromError(problem.ErrRateLimited(detail)))
}

// sweepLoop drops idle buckets; run for the lifetime of the process.
func (l *rateLimits) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(ratelimit.DefaultIdleTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.login.Sweep()
			l.registration.Sweep()
			l.plugin.Sweep()
			l.api.Sweep()
		}
	}
}

var _ = context.Background
