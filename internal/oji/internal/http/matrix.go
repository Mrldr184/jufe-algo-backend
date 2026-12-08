package http

// GET /api/contests/{id}/matrix (08 §2.16-3): the matrix endpoint belongs to OJI.
//
// Thin adapter only: resolve the session principal, call the use case, map the app
// DTO onto the generated contract type. No SQL, no HTTP fetching, no caching here.

import (
	"context"

	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
)

// MatrixUseCase is the narrow matrix surface this adapter needs.
type MatrixUseCase interface {
	Get(ctx context.Context, actor authz.Principal, contestID string) (app.ContestMatrix, error)
}

// MatrixHandler implements the getContestMatrix operation.
type MatrixHandler struct {
	sessions SessionReader
	roles    RoleReader
	matrix   MatrixUseCase
}

// NewMatrixHandler builds the handler from narrow ports.
func NewMatrixHandler(sessions SessionReader, roles RoleReader, matrix MatrixUseCase) *MatrixHandler {
	return &MatrixHandler{sessions: sessions, roles: roles, matrix: matrix}
}

// principal resolves the caller from the session (same seam as the other OJI handlers).
func (h *MatrixHandler) principal(ctx context.Context) (authz.Principal, error) {
	userID := h.sessions.UserID(ctx)
	return h.roles.Principal(ctx, userID)
}

// GetContestMatrix returns the site matrix plus the official ranks. External
// failures are already degraded by the use case (200 + false/null); only real
// errors (401/404/500) leave this handler.
func (h *MatrixHandler) GetContestMatrix(ctx context.Context,
	request privateapi.GetContestMatrixRequestObject) (privateapi.GetContestMatrixResponseObject, error) {
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.matrix.Get(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetContestMatrix200JSONResponse(matrixJSON(view)), nil
}

// matrixJSON maps the assembled matrix onto the contract type. official_rank is
// a pointer: missing means JSON null, never 0.
func matrixJSON(view app.ContestMatrix) privateapi.ContestMatrix {
	problems := make([]privateapi.ContestMatrixProblem, 0, len(view.Problems))
	for _, problem := range view.Problems {
		item := privateapi.ContestMatrixProblem{ProblemKey: problem.Key, AcCount: int(problem.ACCount)}
		if problem.Name != "" {
			name := problem.Name
			item.ProblemName = &name
		}
		problems = append(problems, item)
	}
	rows := make([]privateapi.ContestMatrixRow, 0, len(view.Rows))
	for _, row := range view.Rows {
		rank := row.Rank
		rows = append(rows, privateapi.ContestMatrixRow{
			UserId: openapi_types.UUID(mustUUID(row.UserID)), Username: row.Username,
			Name: row.Name, ClassName: row.ClassName, AcCount: int(row.ACCount),
			Rank: &rank, OfficialRank: row.OfficialRank,
		})
	}
	return privateapi.ContestMatrix{
		ContestId:             openapi_types.UUID(mustUUID(view.ContestID)),
		Platform:              privateapi.Platform(view.Platform),
		Problems:              problems,
		Rows:                  rows,
		OfficialRankAvailable: view.OfficialRankAvailable,
		GeneratedAt:           view.GeneratedAt,
	}
}
