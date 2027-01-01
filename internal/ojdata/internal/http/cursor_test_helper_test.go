package http

// Shared helpers for the OJD HTTP cursor/link tests.

import (
	"net/url"
	"testing"
	"time"
)

// encodeCursorKeyTest is a test-only wrapper around the unexported cursor helper.
func encodeCursorKeyTest(key string, now time.Time) (string, error) {
	encoded := encodeCursorKey(key, now)
	if encoded == nil {
		return "", nil
	}
	return *encoded, nil
}

// parsePageLink parses one emitted page link URL.
func parsePageLink(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse link %q: %v", raw, err)
	}
	return parsed
}
