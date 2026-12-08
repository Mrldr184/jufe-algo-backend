package domain

import (
	"errors"
	"fmt"
)

// Error is a business-rule failure carrying the stable problem code
// (00 §5.3). The HTTP layer maps Code to a status; nothing here knows HTTP.
type Error struct {
	Code    string
	Message string
}

// Error implements error.
func (e *Error) Error() string { return e.Message }

// Codes from the error dictionary in 00 §5.3.
const (
	CodeInvalidArgument    = "INVALID_ARGUMENT"
	CodeNotFound           = "NOT_FOUND"
	CodeAlreadyExists      = "ALREADY_EXISTS"
	CodeFailedPrecondition = "FAILED_PRECONDITION"
	CodeUnprocessable      = "UNPROCESSABLE"
)

// InvalidArgument reports a malformed request value.
func InvalidArgument(format string, args ...any) error {
	return &Error{Code: CodeInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

// NotFound reports a missing resource.
func NotFound(format string, args ...any) error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}

// AlreadyExists reports a uniqueness violation.
func AlreadyExists(format string, args ...any) error {
	return &Error{Code: CodeAlreadyExists, Message: fmt.Sprintf(format, args...)}
}

// FailedPrecondition reports a rule that blocks an otherwise valid operation
// (delete a class with members, merge into an archived class, ...).
func FailedPrecondition(format string, args ...any) error {
	return &Error{Code: CodeFailedPrecondition, Message: fmt.Sprintf(format, args...)}
}

// Unprocessable reports a well-formed value that contradicts existing data
// (name mismatch during claim, unknown class name, ...).
func Unprocessable(format string, args ...any) error {
	return &Error{Code: CodeUnprocessable, Message: fmt.Sprintf(format, args...)}
}

// CodeOf extracts the problem code from err; ok is false for non-domain errors.
func CodeOf(err error) (code string, ok bool) {
	var de *Error
	if errors.As(err, &de) {
		return de.Code, true
	}
	return "", false
}
