// Package session owns the ADR-001 server-side session stack: the scs Manager,
// the PostgreSQL Store (token hashes in platform.sessions), session_version
// enforcement, expiry cleanup, and the token helper in this file.
//
// The cookie shape is fixed by ADR-001 / 《接口怎么走》 (HttpOnly, SameSite=Lax, Path=/,
// no Domain) and stays a browser-session cookie by default; ADR-030 adds the opt-in
// "remember me" variant (persistent cookie, 7 day idle / 30 day absolute).
package session

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"
)

// DefaultCookieName is the session cookie name fixed by ADR-001.
const DefaultCookieName = "jufe_sid"

// NewToken returns a 32-byte crypto/rand token as lowercase hex, matching the
// session/CSRF token rule in 《接口怎么走》 (32B random, no HMAC/SESSION_SECRET).
func NewToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// tokenBytes is the length fixed by 《接口怎么走》 (32B crypto/rand, no HMAC/SESSION_SECRET).
const tokenBytes = 32

// NewCSRFToken mints a 32-byte random CSRF token (base64url, no padding).
func NewCSRFToken() (string, error) {
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate csrf token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// EqualToken compares two tokens in constant time (CSRF double submit).
//
// Comparing via subtle avoids leaking the matching prefix length through timing.
func EqualToken(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

// CleanupInterval is the 《数据长什么样》 requirement (每分钟清理 expiry < now() 的行).
const CleanupInterval = time.Minute

// RunCleanup deletes expired sessions until ctx is cancelled.
//
// It is a blocking loop owned by cmd/server (no init()/global goroutine, 《代码怎么组织》 #7).
// A failed sweep is logged and retried on the next tick; it never stops the loop.
func RunCleanup(ctx context.Context, store *Store, interval time.Duration, logger *slog.Logger) {
	if interval <= 0 {
		interval = CleanupInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep(ctx, store, logger)
		}
	}
}

// sweep performs one cleanup pass (also reachable from tests).
func sweep(ctx context.Context, store *Store, logger *slog.Logger) {
	deleted, err := store.DeleteExpired(ctx)
	if err != nil {
		logger.WarnContext(ctx, "session cleanup failed", "error", err)
		return
	}
	if deleted > 0 {
		logger.DebugContext(ctx, "session cleanup", "deleted", deleted)
	}
}
