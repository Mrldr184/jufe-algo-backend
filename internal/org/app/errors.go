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
// render the same status/code.
//
// Status choice (project owner ruling 2026-12-08): roster data pointing at a missing or
// archived class is UNPROCESSABLE (422) — the data does not satisfy a
// precondition. 409 stays reserved for state/CAS conflicts and duplicates.
//
// The rendered detail keeps the *outer* message, not just the inner domain
// message: the roster parser wraps row failures as "文件 X：第 N 行：…" and
// 08 §2.4 #6 requires the file+line in the response, so unwrapping to
// de.Message would drop exactly the part an admin needs to fix the file.
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	detail := err.Error()
	switch de.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(detail)
	case domain.CodeNotFound:
		return problem.ErrNotFound(detail)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, detail)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, detail)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(detail)
	default:
		return err
	}
}
