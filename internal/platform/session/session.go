// Package session is the W0 placeholder for server-side session handling.
//
// Full scs Manager + PostgreSQL Store + session_version checks land in
// W1-B06/B07 (see docs/架构重构/06 W1-B06/B07). For W0-14 this package only
// owns the cookie shape from ADR-001 / 00 §5.4 so the fake /api/auth/session
// handlers can set and clear a real-looking jufe_sid cookie.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
)

// DefaultCookieName is the session cookie name fixed by ADR-001.
const DefaultCookieName = "jufe_sid"

// Cookie is a placeholder session cookie writer (scs Store comes in W1-B06).
type Cookie struct {
	Name   string
	Secure bool
}

// NewCookie builds the W0 cookie writer; empty name falls back to jufe_sid.
func NewCookie(name string, secure bool) Cookie {
	if name == "" {
		name = DefaultCookieName
	}
	return Cookie{Name: name, Secure: secure}
}

// SetPlaceholder writes a session cookie carrying a fresh random token and
// returns that token (W0 never stores it server-side; W1-B06 replaces this).
func (c Cookie) SetPlaceholder(w http.ResponseWriter) (string, error) {
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	c.set(w, token, 0)
	return token, nil
}

// Clear writes the cookie-clearing header (Max-Age=0) for logout.
func (c Cookie) Clear(w http.ResponseWriter) {
	c.set(w, "", -1)
}

// set applies ADR-001 cookie attributes: HttpOnly, SameSite=Lax, Path=/, no
// Domain, session cookie (maxAge 0) or a clearing cookie (maxAge -1).
func (c Cookie) set(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// NewToken returns a 32-byte crypto/rand token as lowercase hex, matching the
// session/CSRF token rule in 00 §5.4 (32B random, no HMAC/SESSION_SECRET).
func NewToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
