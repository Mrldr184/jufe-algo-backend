// Package domain holds the CNT content rules: pure functions and value objects
// with zero IO (no pgx, no HTTP, no time.Now). Use cases translate these errors
// once at the app boundary.
package domain

import "fmt"

// Code is the closed vocabulary of CNT rule failures (00 §5.3).
type Code string

const (
	// CodeInvalidArgument is malformed or out-of-range request data (400).
	CodeInvalidArgument Code = "INVALID_ARGUMENT"
	// CodeUnprocessable is well-formed input that cannot be accepted (422).
	CodeUnprocessable Code = "UNPROCESSABLE"
	// CodeNotFound hides missing or inaccessible private resources (404).
	CodeNotFound Code = "NOT_FOUND"
)

// Error is the single CNT rule failure type. app.AsProblem maps it to problem+json.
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

// NotFound reports a 404 (private resources never reveal merely "forbidden").
func NotFound(format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}
