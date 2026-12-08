package app

import (
	"errors"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team/internal/domain"
)

// AsProblem translates TEAM domain errors into problem+json errors.
//
// R-W4-10: uniqueness -> 409 ALREADY_EXISTS; state/capacity -> 409
// FAILED_PRECONDITION; out-of-range parameters/limits -> 422 UNPROCESSABLE.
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
