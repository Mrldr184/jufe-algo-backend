package httpkit

// Conditional requests (RFC 9110 §13.1.2).
//
// The generated strict-server handlers receive If-None-Match as a parameter
// instead of an *http.Request, so they cannot call NotModified directly. This
// predicate keeps the matching rules in one place and reuses the same comparison
// as NotModified.

import "strings"

// IfNoneMatch reports whether an If-None-Match header value matches etag.
//
// "*" matches any current representation and a comma-separated list matches when
// one member equals etag, so a handler can return its generated 304 response
// object. A missing header (nil) or an empty validator never matches; callers
// then serve the full representation.
func IfNoneMatch(header *string, etag string) bool {
	if header == nil || etag == "" {
		return false
	}
	raw := strings.TrimSpace(*header)
	if raw == "*" {
		return true
	}
	return matchesETag(raw, etag)
}
