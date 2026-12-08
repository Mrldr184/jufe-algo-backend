package app

// Boundary error mapping for ADM use cases. Rule failures come from
// internal/domain; infrastructure errors stay opaque 500s.

import (
	"errors"

	"jufe-algo/internal/adm/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// AsProblem translates a domain error to the single boundary error type; other
// errors pass through untouched (rendered as 500 by the composition root).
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
		return problem.ErrInternal("ADM 规则错误码未映射。")
	}
}
