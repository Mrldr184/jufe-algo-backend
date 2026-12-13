package codeforces

// Failure classification for the CodeForces user.status API.
//
// The API answers in two layers, and only one of them can mean "the handle does not
// exist": an HTTP 400 whose JSON body carries the complaint
// "handle: User with handle <handle> not found". Everything else (bare 404/5xx,
// Cloudflare pages, a throttle complaint) is a platform-side problem, so it must not
// be reported as a wrong binding. The worker maps fetch.FailureKind onto error_code;
// none of these strings are ever stored (08 §2.7-5).

import (
	"encoding/json"
	"net/http"
	"strings"

	"jufe-algo/internal/oji/internal/fetch"
)

// failureForStatus classifies one non-200 response.
func failureForStatus(status int, body []byte) *fetch.FetchError {
	if status == http.StatusBadRequest {
		if _, ok := handleMissingComment(body); ok {
			return fetch.NewFailure(fetch.FailureHandleMissing, platformName, nil)
		}
	}
	return fetch.NewStatusFailure(platformName, status, nil)
}

// statusFailureFromComment maps a user.status=FAILED complaint onto a structured kind.
// Only the explicit throttle complaint is a rate limit; "temporarily unavailable"
// means the platform is unusable right now, which is a different answer to the user.
func statusFailureFromComment(comment string) *fetch.FetchError {
	if rateLimitedComment(comment) {
		return fetch.NewFailure(fetch.FailureRateLimited, platformName, nil)
	}
	return fetch.NewFailure(fetch.FailureDataUnavailable, platformName, nil)
}

// handleMissingComment decodes a 400 user.status body and reports whether it carries
// the documented handle-not-found complaint (both phrases are required).
func handleMissingComment(body []byte) (string, bool) {
	var decoded apiResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", false
	}
	comment := strings.TrimSpace(decoded.Comment)
	if !containsFold(comment, "user with handle") || !containsFold(comment, "not found") {
		return "", false
	}
	return comment, true
}

// retryableComment reports whether the complaint is worth retrying in-process.
func retryableComment(comment string) bool {
	return rateLimitedComment(comment) || containsFold(comment, "temporarily unavailable")
}

// rateLimitedComment reports the documented throttle complaint.
func rateLimitedComment(comment string) bool {
	return containsFold(comment, "call limit exceeded")
}

// containsFold is a case-insensitive substring check (upstream phrases vary in case).
func containsFold(text, needle string) bool {
	return strings.Contains(strings.ToLower(text), needle)
}
