package session

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
)

// tokenBytes is the length fixed by 00 §5.4 (32B crypto/rand, no HMAC/SESSION_SECRET).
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
