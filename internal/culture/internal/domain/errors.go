package domain

// CUL business-rule errors. The domain never imports net/http: every failure
// carries a stable problem code (《接口怎么走》) plus a sentinel cause so use cases and
// tests can reason with errors.Is, and the HTTP boundary maps the code exactly
// once (《代码怎么组织》).

import (
	"errors"
	"fmt"
)

// Sentinel causes. Wrap them, never compare error strings.
var (
	// ErrInvalidArgument: malformed request (400).
	ErrInvalidArgument = errors.New("culture: invalid argument")
	// ErrForbidden: the actor may not perform this action (403).
	ErrForbidden = errors.New("culture: forbidden")
	// ErrNotFound: the resource does not exist for this actor (404).
	ErrNotFound = errors.New("culture: not found")
	// ErrFailedPrecondition: the state machine or a quota blocks the action (409).
	ErrFailedPrecondition = errors.New("culture: failed precondition")
	// ErrUnprocessable: a well-formed value contradicts the data (422).
	ErrUnprocessable = errors.New("culture: unprocessable")

	// ErrInvalidTransition: the requested status change is not on the 《接口怎么走》 whitelist.
	ErrInvalidTransition = errors.New("culture: invalid status transition")
	// ErrPinnedLimit: pinning would exceed the global limit of 3.
	ErrPinnedLimit = errors.New("culture: pinned article limit reached")
	// ErrRejectReasonRequired: REJECTED without a non-empty reject_reason.
	ErrRejectReasonRequired = errors.New("culture: reject reason required")
	// ErrOnlyPublished: only PUBLISHED articles may be interacted with.
	ErrOnlyPublished = errors.New("culture: only published articles are interactive")
	// ErrEmptyPatch: the PATCH body carries no field at all.
	ErrEmptyPatch = errors.New("culture: empty patch")
	// ErrHonorInList: HONOR is long-form only and never appears in the article list.
	ErrHonorInList = errors.New("culture: HONOR category is not listable")
	// ErrValidation: a field failed its length/enum/format rule.
	ErrValidation = errors.New("culture: validation failed")
)

// Problem codes from 《接口怎么走》 (only the ones this domain emits).
const (
	CodeInvalidArgument    = "INVALID_ARGUMENT"
	CodeForbidden          = "PERMISSION_DENIED"
	CodeNotFound           = "NOT_FOUND"
	CodeFailedPrecondition = "FAILED_PRECONDITION"
	CodeUnprocessable      = "UNPROCESSABLE"
)

// Error is a CUL rule failure carrying a problem code and its sentinel cause.
type Error struct {
	Code    string
	Kind    error
	Message string
}

// Error implements error.
func (e *Error) Error() string { return e.Message }

// Unwrap exposes the sentinel cause to errors.Is.
func (e *Error) Unwrap() error { return e.Kind }

func newError(code string, kind error, format string, args ...any) error {
	return &Error{Code: code, Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// InvalidArgument reports a malformed request value (400).
func InvalidArgument(format string, args ...any) error {
	return newError(CodeInvalidArgument, ErrInvalidArgument, format, args...)
}

// EmptyPatch reports a PATCH body with no field at all (400).
func EmptyPatch(format string, args ...any) error {
	return newError(CodeInvalidArgument, ErrEmptyPatch, format, args...)
}

// Forbidden reports a denied action (403).
func Forbidden(format string, args ...any) error {
	return newError(CodeForbidden, ErrForbidden, format, args...)
}

// NotFound reports a resource invisible to this actor (404).
func NotFound(format string, args ...any) error {
	return newError(CodeNotFound, ErrNotFound, format, args...)
}

// FailedPrecondition reports a state/quota conflict (409).
func FailedPrecondition(kind error, format string, args ...any) error {
	if kind == nil {
		kind = ErrFailedPrecondition
	}
	return newError(CodeFailedPrecondition, kind, format, args...)
}

// Unprocessable reports a value that contradicts existing data (422).
func Unprocessable(kind error, format string, args ...any) error {
	if kind == nil {
		kind = ErrUnprocessable
	}
	return newError(CodeUnprocessable, kind, format, args...)
}

// Validation is the shorthand for a 422 field-rule failure.
func Validation(format string, args ...any) error {
	return Unprocessable(ErrValidation, format, args...)
}

// CodeOf extracts the problem code from err; ok is false for non-domain errors.
func CodeOf(err error) (code string, ok bool) {
	var target *Error
	if errors.As(err, &target) {
		return target.Code, true
	}
	return "", false
}
