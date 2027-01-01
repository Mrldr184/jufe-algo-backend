// Package httpkit holds the HTTP response helpers shared by all handlers.
//
// Scope: JSON / OK / Created / Accepted / NoContent / Page / File and the
// Parse* request binders. Error mapping lives in problem + httpapi.ErrorEncoder.
package httpkit

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// JSON writes v as application/json with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	// Headers are already committed; an encode failure cannot be reported here.
	_ = json.NewEncoder(w).Encode(v)
}

// OK writes a 200 application/json response.
func OK(w http.ResponseWriter, v any) { JSON(w, http.StatusOK, v) }

// Created writes 201 with a Location header (《接口怎么走》 #1: 创建 201+Location).
func Created(w http.ResponseWriter, location string, v any) {
	if location != "" {
		w.Header().Set("Location", location)
	}
	JSON(w, http.StatusCreated, v)
}

// Accepted writes 202 with Location and Retry-After (《接口怎么走》 #8: 异步 202).
func Accepted(w http.ResponseWriter, location string, retryAfterSeconds int, v any) {
	if location != "" {
		w.Header().Set("Location", location)
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	JSON(w, http.StatusAccepted, v)
}

// NoContent writes an empty 204 response.
func NoContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// Error writes an RFC 9457 problem+json response.
func Error(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	problem.WriteError(w, r, status, code, detail)
}

// WriteError maps a boundary *problem.Error (or unknown error) to problem+json.
// Handlers behind the ErrorEncoder normally just return the error instead.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	problem.Write(w, r, problem.FromError(err))
}

// Conditional requests (RFC 9110 §13.1.2).
//
// The generated strict-server handlers receive If-None-Match as a parameter
// instead of an *http.Request, so they cannot call NotModified directly. This
// predicate keeps the matching rules in one place and reuses the same comparison
// as NotModified.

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
