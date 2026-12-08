package domain

import (
	"errors"
	"fmt"
)

// Error is a TASK business-rule failure carrying the stable problem code
// (00 §5.3). app.AsProblem maps Code to a problem+json status; nothing here
// knows HTTP or the DB.
type Error struct {
	Code    string
	Message string
}

// Error implements error.
func (e *Error) Error() string { return e.Message }

// Codes from the error dictionary in 00 §5.3.
const (
	CodeUnprocessable      = "UNPROCESSABLE"
	CodeNotFound           = "NOT_FOUND"
	CodeAlreadyExists      = "ALREADY_EXISTS"
	CodeFailedPrecondition = "FAILED_PRECONDITION"
)

// Unprocessable reports malformed input or a value over a documented limit
// (R-W4-10: 参数/上限 -> 422).
func Unprocessable(format string, args ...any) error {
	return &Error{Code: CodeUnprocessable, Message: fmt.Sprintf(format, args...)}
}

// NotFound reports a missing task/item/resource.
func NotFound(format string, args ...any) error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}

// AlreadyExists reports a uniqueness violation.
func AlreadyExists(format string, args ...any) error {
	return &Error{Code: CodeAlreadyExists, Message: fmt.Sprintf(format, args...)}
}

// FailedPrecondition reports a state that blocks an otherwise valid operation
// (already archived, archived task cannot be confirmed, ...) -> 409.
func FailedPrecondition(format string, args ...any) error {
	return &Error{Code: CodeFailedPrecondition, Message: fmt.Sprintf(format, args...)}
}

// CodeOf extracts the problem code from err; ok is false for non-domain errors.
func CodeOf(err error) (code string, ok bool) {
	var de *Error
	if errors.As(err, &de) {
		return de.Code, true
	}
	return "", false
}
