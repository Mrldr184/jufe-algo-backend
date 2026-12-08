package problem

import (
	"errors"
	"fmt"
	"net/http"
)

// Error is the single boundary error type (附录 I §1: 错误只在边界映射一次).
//
// Use cases return *Error carrying code + status + user-facing detail; the HTTP
// boundary (httpapi.ErrorEncoder) turns it into problem+json exactly once.
// Do not wrap errors in extra custom types per layer.
type Error struct {
	Status   int
	Code     Code
	Detail   string
	Metadata map[string]any
}

// Error implements the error interface; the message is for logs, not for users.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Detail)
}

// New builds a boundary error with the default status for code.
func New(code Code, detail string) *Error {
	return &Error{Status: StatusFor(code), Code: code, Detail: detail}
}

// WithStatus overrides the default status (e.g. ALREADY_EXISTS vs FAILED_PRECONDITION, both 409).
func (e *Error) WithStatus(status int) *Error {
	e.Status = status
	return e
}

// WithMetadata attaches structured metadata (problem.metadata).
func (e *Error) WithMetadata(metadata map[string]any) *Error {
	e.Metadata = metadata
	return e
}

// AsError extracts a *Error from err, returning nil when err is not one.
func AsError(err error) *Error {
	var target *Error
	if errors.As(err, &target) {
		return target
	}
	return nil
}

// Shorthand builders keep the code vocabulary closed and call sites short.
func ErrInvalid(detail string) *Error             { return New(InvalidArgument, detail) }
func ErrUnauthenticated(detail string) *Error     { return New(Unauthenticated, detail) }
func ErrForbidden(detail string) *Error           { return New(PermissionDenied, detail) }
func ErrCSRF(detail string) *Error                { return New(CSRFFailed, detail) }
func ErrNotFound(detail string) *Error            { return New(NotFound, detail) }
func ErrConflict(code Code, detail string) *Error { return New(code, detail) }
func ErrUnprocessable(detail string) *Error       { return New(Unprocessable, detail) }
func ErrRateLimited(detail string) *Error         { return New(RateLimited, detail) }
func ErrInternal(detail string) *Error            { return New(Internal, detail) }
func ErrUnavailable(detail string) *Error         { return New(Unavailable, detail) }

// FromError maps any error to the problem payload written to the client.
//
// Unknown errors must not leak internals (03 §httpkit): they become a generic
// 500 INTERNAL. *Error values are passed through with their own code/status.
func FromError(err error) Problem {
	if boundary := AsError(err); boundary != nil {
		return Problem{
			Status:   boundary.Status,
			Code:     boundary.Code,
			Detail:   boundary.Detail,
			Metadata: boundary.Metadata,
		}
	}
	return Problem{
		Status: http.StatusInternalServerError,
		Code:   Internal,
		Detail: "服务内部错误，请稍后重试。",
	}
}
