package app

import (
	"errors"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"
)

// AsProblem translates TASK domain errors into problem+json errors. The HTTP
// boundary calls it once; callers inside the domain never see HTTP.
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	switch de.Code {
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
