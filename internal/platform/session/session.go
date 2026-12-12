// Package session owns the ADR-001 server-side session stack: the scs Manager,
// the PostgreSQL Store (token hashes in platform.sessions), session_version
// enforcement, expiry cleanup, and the token helper in this file.
//
// The cookie shape is fixed by ADR-001 / 00 §5.4 (HttpOnly, SameSite=Lax, Path=/,
// no Domain) and stays a browser-session cookie by default; ADR-030 adds the opt-in
// "remember me" variant (persistent cookie, 7 day idle / 30 day absolute).
package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// DefaultCookieName is the session cookie name fixed by ADR-001.
const DefaultCookieName = "jufe_sid"

// NewToken returns a 32-byte crypto/rand token as lowercase hex, matching the
// session/CSRF token rule in 00 §5.4 (32B random, no HMAC/SESSION_SECRET).
func NewToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
