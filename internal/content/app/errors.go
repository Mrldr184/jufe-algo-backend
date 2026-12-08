package app

import (
	"errors"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// AsProblem translates CNT rule failures into problem+json errors exactly once
// at the boundary. Errors that are not domain failures (authz, infra) pass
// through untouched.
func AsProblem(err error) error {
	var ruleErr *domain.Error
	if !errors.As(err, &ruleErr) {
		return err
	}
	switch ruleErr.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(ruleErr.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(ruleErr.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(ruleErr.Message)
	default:
		return err
	}
}
