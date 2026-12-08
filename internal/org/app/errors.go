package app

import (
	"errors"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// AsProblem translates ORG domain errors into problem+json errors.
//
// It lives in app (not in the HTTP adapter) because both the private HTTP
// handler and the claim registrar adapter (called by IAM's public handler) must
// render the same status/code. A domain FailedPrecondition becomes 409: the
// request is well-formed and the client cannot fix it by editing input — the
// roster points at server-side data (a missing/archived class) that needs an
// administrator to re-import. (422 would wrongly blame the request body.)
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	switch de.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(de.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(de.Message)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, de.Message)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, de.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(de.Message)
	default:
		return err
	}
}
