package app

import (
	"errors"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// AsProblem translates CUL domain errors into problem+json errors exactly once.
// Handlers call it at the boundary so domain never imports net/http.
func AsProblem(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Code {
		case domain.CodeInvalidArgument:
			return problem.ErrInvalid(de.Message)
		case domain.CodeForbidden:
			return problem.ErrForbidden(de.Message)
		case domain.CodeNotFound:
			return problem.ErrNotFound(de.Message)
		case domain.CodeFailedPrecondition:
			return problem.ErrConflict(problem.FailedPrecondition, de.Message)
		case domain.CodeUnprocessable:
			return problem.ErrUnprocessable(de.Message)
		}
	}
	return err
}
