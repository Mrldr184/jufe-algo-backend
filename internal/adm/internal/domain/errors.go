// Package domain holds the ADM business rules: pure functions and value
// objects with zero IO (no pgx, no HTTP, no time.Now). Use cases translate
// these errors once at the app boundary.
package domain

import "fmt"

// Code is the closed vocabulary of ADM rule failures (00 §5.3).
type Code string

const (
	// CodeInvalidArgument is malformed or out-of-range request data (400).
	CodeInvalidArgument Code = "INVALID_ARGUMENT"
	// CodeUnprocessable is well-formed input that violates a fixed config
	// structure (422); the key itself may be unknown but the value cannot be
	// accepted as-is.
	CodeUnprocessable Code = "UNPROCESSABLE"
	// CodeNotFound hides a missing config key (404).
	CodeNotFound Code = "NOT_FOUND"
)

// Error is the single ADM rule failure type. app.AsProblem maps it to problem+json.
type Error struct {
	Code    Code
	Message string
}

// Error implements error; the message is user-facing.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// InvalidArgument reports a 400 field violation.
func InvalidArgument(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

// Unprocessable reports a 422 semantic rejection.
func Unprocessable(format string, args ...any) *Error {
	return &Error{Code: CodeUnprocessable, Message: fmt.Sprintf(format, args...)}
}

// NotFound reports a 404 for a missing configuration key.
func NotFound(format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}
